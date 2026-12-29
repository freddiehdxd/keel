package media

import (
	"bytes"
	"context"
	"errors"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/keeltest"
)

// tools returns the programs, or skips the test when ffmpeg is not
// installed (fails when KEEL_TEST_REQUIRE lists ffmpeg).
func tools(t *testing.T) *Tools {
	t.Helper()
	tl, err := Find(Options{})
	if err != nil {
		if keeltest.Required("ffmpeg") {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	return tl
}

// sample makes a short test video with a picture, a tone and some tags a
// phone would add. kind is "mp4" or "webm".
func sample(t *testing.T, tl *Tools, kind string, size string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "sample."+kind)
	args := []string{"-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=" + size + ":rate=15",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-metadata", "title=private title", "-metadata", "location=+48.8584+002.2945/",
		"-shortest"}
	if kind == "webm" {
		args = append(args, "-c:v", "libvpx", "-b:v", "200k", "-c:a", "libvorbis")
	} else {
		args = append(args, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac")
	}
	args = append(args, "-y", out)
	if msg, err := exec.Command(tl.ffmpeg, args...).CombinedOutput(); err != nil {
		t.Fatalf("making the sample video: %v\n%s", err, msg)
	}
	return out
}

func TestFindSaysHowToInstall(t *testing.T) {
	_, err := Find(Options{FFmpeg: filepath.Join(t.TempDir(), "no-such-ffmpeg")})
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{"winget install", "apt install ffmpeg", "FFMPEG_PATH"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message does not mention %q: %s", want, err)
		}
	}
}

func TestProbe(t *testing.T) {
	tl := tools(t)
	for _, tc := range []struct{ kind, contentType, video, audio string }{
		{"mp4", "video/mp4", "h264", "aac"},
		{"webm", "video/webm", "vp8", "vorbis"},
	} {
		info, err := tl.Probe(context.Background(), sample(t, tl, tc.kind, "320x240"), tc.contentType)
		if err != nil {
			t.Fatalf("%s: %v", tc.kind, err)
		}
		if info.Width != 320 || info.Height != 240 || info.VideoCodec != tc.video || info.AudioCodec != tc.audio {
			t.Errorf("%s: %+v", tc.kind, info)
		}
		if info.Duration < 1500*time.Millisecond || info.Duration > 2500*time.Millisecond {
			t.Errorf("%s: duration %s", tc.kind, info.Duration)
		}
		if !info.HasVideo() || !info.HasAudio() {
			t.Errorf("%s: streams not reported", tc.kind)
		}
	}
}

func TestPoster(t *testing.T) {
	tl := tools(t)
	in := sample(t, tl, "mp4", "640x360")
	out := filepath.Join(t.TempDir(), "poster.jpg")
	if err := tl.Poster(context.Background(), in, "video/mp4", out, time.Second, 320); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := jpeg.Decode(f)
	if err != nil {
		t.Fatalf("the poster is not a JPEG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 320 || b.Dy() != 180 {
		t.Errorf("poster is %dx%d; want 320x180", b.Dx(), b.Dy())
	}
}

func TestTranscode(t *testing.T) {
	tl := tools(t)
	ctx := context.Background()
	// An odd height, to check both sides come out even.
	in := sample(t, tl, "webm", "1280x962")
	out := filepath.Join(t.TempDir(), "out.mp4")
	if err := tl.Transcode(ctx, in, "video/webm", out, TranscodeOptions{}); err != nil {
		t.Fatal(err)
	}
	info, err := tl.Probe(ctx, out, "video/mp4")
	if err != nil {
		t.Fatal(err)
	}
	if info.VideoCodec != "h264" || info.AudioCodec != "aac" {
		t.Errorf("codecs: %+v", info)
	}
	if info.Height != 720 || info.Width%2 != 0 || info.Width < 950 || info.Width > 960 {
		t.Errorf("size %dx%d; want about 958x720 with even sides", info.Width, info.Height)
	}

	// A small video keeps its size.
	small := filepath.Join(t.TempDir(), "small.mp4")
	if err := tl.Transcode(ctx, sample(t, tl, "mp4", "320x240"), "video/mp4", small, TranscodeOptions{}); err != nil {
		t.Fatal(err)
	}
	if info, _ := tl.Probe(ctx, small, "video/mp4"); info.Width != 320 || info.Height != 240 {
		t.Errorf("a small video was resized to %dx%d", info.Width, info.Height)
	}

	// The index is at the front, so a browser can start playing at once:
	// the "moov" box comes before the "mdat" box.
	data, _ := os.ReadFile(out)
	moov, mdat := bytes.Index(data, []byte("moov")), bytes.Index(data, []byte("mdat"))
	if moov < 0 || mdat < 0 || moov > mdat {
		t.Errorf("moov at %d, mdat at %d: the index is not at the front", moov, mdat)
	}
}

func TestTranscodeDropsTagsLikeTheLocation(t *testing.T) {
	tl := tools(t)
	in := sample(t, tl, "mp4", "320x240")
	before, _ := os.ReadFile(in)
	if !bytes.Contains(before, []byte("private title")) {
		t.Fatal("the sample does not carry the tag this test looks for")
	}
	out := filepath.Join(t.TempDir(), "clean.mp4")
	if err := tl.Transcode(context.Background(), in, "video/mp4", out, TranscodeOptions{}); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(out)
	for _, tag := range []string{"private title", "48.8584"} {
		if bytes.Contains(after, []byte(tag)) {
			t.Errorf("the copy still carries %q", tag)
		}
	}
}

func TestTranscodeLimits(t *testing.T) {
	tl := tools(t)
	ctx := context.Background()
	in := sample(t, tl, "mp4", "320x240")
	out := filepath.Join(t.TempDir(), "short.mp4")
	if err := tl.Transcode(ctx, in, "video/mp4", out, TranscodeOptions{MaxDuration: 500 * time.Millisecond}); err != nil {
		t.Fatal(err)
	}
	if info, _ := tl.Probe(ctx, out, "video/mp4"); info.Duration > time.Second {
		t.Errorf("the copy is %s long; the limit was half a second", info.Duration)
	}
}

func TestFilesThatAreNotWhatTheySay(t *testing.T) {
	tl := tools(t)
	ctx := context.Background()
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret.txt")
	os.WriteFile(secret, []byte("do not read me"), 0o600)

	// A playlist that points at another file, named like a video. With the
	// container forced, ffmpeg never treats it as a playlist.
	playlist := filepath.Join(dir, "playlist.mp4")
	os.WriteFile(playlist, []byte("ffconcat version 1.0\nfile '"+filepath.ToSlash(secret)+"'\n"), 0o600)
	hls := filepath.Join(dir, "hls.mp4")
	os.WriteFile(hls, []byte("#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:10.0,\nfile://"+filepath.ToSlash(secret)+"\n#EXT-X-ENDLIST\n"), 0o600)
	text := filepath.Join(dir, "text.webm")
	os.WriteFile(text, []byte(strings.Repeat("just text ", 100)), 0o600)

	for _, tc := range []struct{ path, contentType string }{
		{playlist, "video/mp4"}, {hls, "video/mp4"}, {text, "video/webm"},
	} {
		if _, err := tl.Probe(ctx, tc.path, tc.contentType); !errors.Is(err, ErrUnreadable) {
			t.Errorf("Probe(%s): %v; want ErrUnreadable", filepath.Base(tc.path), err)
		}
		out := filepath.Join(dir, "out.mp4")
		if err := tl.Transcode(ctx, tc.path, tc.contentType, out, TranscodeOptions{}); !errors.Is(err, ErrUnreadable) {
			t.Errorf("Transcode(%s): %v; want ErrUnreadable", filepath.Base(tc.path), err)
		}
	}
	// The container is the one Keel detected, never ffmpeg's own guess: a
	// real WebM file handed over as MP4 is refused, not quietly accepted.
	if _, err := tl.Probe(ctx, sample(t, tl, "webm", "320x240"), "video/mp4"); !errors.Is(err, ErrUnreadable) {
		t.Errorf("a WebM file read as MP4: %v; want ErrUnreadable", err)
	}
	if _, err := tl.Probe(ctx, text, "application/pdf"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("an unhandled type: %v", err)
	}
}

func TestTheContextStopsTheProgram(t *testing.T) {
	tl := tools(t)
	in := sample(t, tl, "mp4", "1280x720")
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	time.Sleep(5 * time.Millisecond)
	start := time.Now()
	err := tl.Transcode(ctx, in, "video/mp4", filepath.Join(t.TempDir(), "never.mp4"), TranscodeOptions{})
	if err == nil || errors.Is(err, ErrUnreadable) {
		t.Fatalf("err = %v; want a stopped error that is not the input's fault", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("stopping took %s", took)
	}
}
