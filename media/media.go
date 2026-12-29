// Package media makes posters and web-ready copies of uploaded video by
// running the ffmpeg and ffprobe programs.
//
// ffmpeg is not a Go dependency: it is a program that must be installed on
// the machine, found on PATH. Find says clearly how to install it when it is
// missing.
//
// Uploaded video is untrusted input to a very large parser, so every call
// here is as narrow as it can be: the input's format is the one Keel worked
// out from the file's own bytes, never ffmpeg's guess; ffmpeg may open local
// files only, no network and no playlists that point elsewhere; it reads no
// keyboard input; it is stopped when the context ends; and it is started
// directly, with no shell. Run it from a background job with a time limit,
// on files with names the server chose.
package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// ErrNotInstalled means ffmpeg or ffprobe could not be found. The error
// that wraps it says how to install them.
var ErrNotInstalled = errors.New("ffmpeg is not installed")

// ErrUnreadable means ffmpeg could not read the file as the kind of video it
// was said to be. Trying again will not help.
var ErrUnreadable = errors.New("the file could not be read as video")

// ErrUnsupported means the content type is not one this package handles.
var ErrUnsupported = errors.New("that type of file is not handled")

// installHelp is what the "not installed" error tells the reader to do.
const installHelp = "Video processing needs the ffmpeg and ffprobe programs. Install them " +
	"(Windows: winget install Gyan.FFmpeg; Debian or Ubuntu: sudo apt install ffmpeg; macOS: brew install ffmpeg) " +
	"and make sure they are on PATH, or set FFMPEG_PATH and FFPROBE_PATH to their full paths."

// Options say where the programs are. The zero value looks on PATH.
type Options struct {
	// FFmpeg is the path of the ffmpeg program. Empty means "ffmpeg" on
	// PATH.
	FFmpeg string
	// FFprobe is the path of the ffprobe program. Empty means "ffprobe" on
	// PATH.
	FFprobe string
	// Threads is how many threads one ffmpeg run may use. Default 2, so a
	// video being converted leaves the rest of the machine to the site.
	Threads int
}

// LoadOptions reads FFMPEG_PATH and FFPROBE_PATH (both optional).
func LoadOptions(l *config.Loader) Options {
	return Options{
		FFmpeg:  l.String("FFMPEG_PATH", config.Optional()),
		FFprobe: l.String("FFPROBE_PATH", config.Optional()),
	}
}

// Tools runs ffmpeg and ffprobe. Get one from Find.
type Tools struct {
	ffmpeg  string
	ffprobe string
	threads int
}

// Find locates ffmpeg and ffprobe. When either is missing it returns an
// error that wraps ErrNotInstalled and says how to install them. Call it
// when the site starts if video matters to the site, or when a job needs it
// if video is optional.
func Find(o Options) (*Tools, error) {
	t := &Tools{threads: o.Threads}
	if t.threads <= 0 {
		t.threads = 2
	}
	for _, p := range []struct {
		given, name string
		into        *string
	}{{o.FFmpeg, "ffmpeg", &t.ffmpeg}, {o.FFprobe, "ffprobe", &t.ffprobe}} {
		look := p.given
		if look == "" {
			look = p.name
		}
		path, err := exec.LookPath(look)
		if err != nil {
			if p.given != "" {
				return nil, fmt.Errorf("%w: %s was not found at %q. %s", ErrNotInstalled, p.name, p.given, installHelp)
			}
			return nil, fmt.Errorf("%w: %s was not found on PATH. %s", ErrNotInstalled, p.name, installHelp)
		}
		*p.into = path
	}
	// A build of ffmpeg without the H.264 or AAC encoder cannot make the
	// copy browsers play. Say so now, instead of failing every upload.
	out, err := exec.Command(t.ffmpeg, "-hide_banner", "-encoders").Output()
	if err != nil {
		return nil, fmt.Errorf("%w: ffmpeg at %q could not be run. %s", ErrNotInstalled, t.ffmpeg, installHelp)
	}
	if missing := missingEncoders(string(out)); len(missing) > 0 {
		return nil, fmt.Errorf("%w: the ffmpeg at %q was built without %s, which the playable copy needs. Install a full build. %s",
			ErrNotInstalled, t.ffmpeg, strings.Join(missing, " and "), installHelp)
	}
	return t, nil
}

// missingEncoders returns which of the encoders Transcode needs are absent
// from the output of "ffmpeg -encoders".
func missingEncoders(listing string) []string {
	have := map[string]bool{}
	for _, line := range strings.Split(listing, "\n") {
		if f := strings.Fields(line); len(f) >= 2 {
			have[f[1]] = true
		}
	}
	var missing []string
	for _, name := range []string{"libx264", "aac"} {
		if !have[name] {
			missing = append(missing, name)
		}
	}
	return missing
}

// demuxer returns ffmpeg's name for the container of a content type, and
// the extra input options that container needs.
func demuxer(contentType string) (string, []string, error) {
	switch contentType {
	case "video/mp4", "video/quicktime":
		// A QuickTime file can point at other files; never follow that.
		return "mov", []string{"-enable_drefs", "0", "-use_absolute_path", "0"}, nil
	case "video/webm":
		return "matroska", nil, nil
	}
	return "", nil, fmt.Errorf("%w: %s", ErrUnsupported, contentType)
}

// input returns the arguments that describe the input file: local files
// only, the container named, then the file.
func input(path, contentType string) ([]string, error) {
	format, extra, err := demuxer(contentType)
	if err != nil {
		return nil, err
	}
	args := []string{"-protocol_whitelist", "file", "-f", format}
	args = append(args, extra...)
	return append(args, "-i", path), nil
}

// threadArgs limits how many threads decoding and filtering use. They go
// before the input; the encoder's own limit goes with the output.
func (t *Tools) threadArgs() []string {
	n := strconv.Itoa(t.threads)
	return []string{"-threads", n, "-filter_threads", n}
}

// Info is what Probe learns about a video file.
type Info struct {
	// Duration is the length of the file.
	Duration time.Duration
	// Width and Height are the picture's size in pixels; zero when the
	// file has no video.
	Width, Height int
	// VideoCodec and AudioCodec name the first video and audio streams'
	// codecs, or are empty.
	VideoCodec, AudioCodec string
}

// HasVideo reports whether the file has a video stream.
func (i Info) HasVideo() bool { return i.VideoCodec != "" }

// HasAudio reports whether the file has an audio stream.
func (i Info) HasAudio() bool { return i.AudioCodec != "" }

// Probe reads a video file's length, size and codecs. contentType is the
// type Keel detected for the upload (video/mp4, video/quicktime or
// video/webm). It returns ErrUnreadable for a file that is not what its
// type says.
func (t *Tools) Probe(ctx context.Context, path, contentType string) (Info, error) {
	in, err := input(path, contentType)
	if err != nil {
		return Info{}, err
	}
	args := append([]string{"-v", "error", "-of", "json",
		"-show_entries", "format=duration:stream=codec_type,codec_name,width,height"}, in...)
	out, err := t.run(ctx, t.ffprobe, args)
	if err != nil {
		return Info{}, err
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Type   string `json:"codec_type"`
			Name   string `json:"codec_name"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return Info{}, fmt.Errorf("%w: ffprobe's answer could not be read", ErrUnreadable)
	}
	var info Info
	if seconds, err := strconv.ParseFloat(parsed.Format.Duration, 64); err == nil && seconds > 0 {
		info.Duration = time.Duration(seconds * float64(time.Second))
	}
	for _, s := range parsed.Streams {
		switch {
		case s.Type == "video" && info.VideoCodec == "":
			info.VideoCodec, info.Width, info.Height = s.Name, s.Width, s.Height
		case s.Type == "audio" && info.AudioCodec == "":
			info.AudioCodec = s.Name
		}
	}
	return info, nil
}

// Poster writes one frame of a video, taken at the given time, to out as a
// JPEG no wider than maxWidth. When there is no picture at that time (a
// file can have sound that runs longer than its picture), the first frame
// is used instead.
func (t *Tools) Poster(ctx context.Context, in, contentType, out string, at time.Duration, maxWidth int) error {
	err := t.poster(ctx, in, contentType, out, at, maxWidth)
	if errors.Is(err, ErrUnreadable) && at > 0 {
		return t.poster(ctx, in, contentType, out, 0, maxWidth)
	}
	return err
}

// poster is Poster without the fallback.
func (t *Tools) poster(ctx context.Context, in, contentType, out string, at time.Duration, maxWidth int) error {
	inArgs, err := input(in, contentType)
	if err != nil {
		return err
	}
	if maxWidth <= 0 {
		maxWidth = 1280
	}
	args := append([]string{"-nostdin", "-v", "error"}, t.threadArgs()...)
	args = append(args, "-ss", strconv.FormatFloat(at.Seconds(), 'f', 3, 64))
	args = append(args, inArgs...)
	args = append(args,
		"-map", "0:v:0", "-frames:v", "1",
		"-vf", fmt.Sprintf("scale='min(%d,iw)':-2", maxWidth),
		"-q:v", "3", "-map_metadata", "-1", "-fflags", "+bitexact", "-flags:v", "+bitexact",
		"-f", "mjpeg", "-y", out)
	if _, err = t.run(ctx, t.ffmpeg, args); err != nil {
		return err
	}
	// ffmpeg can exit cleanly having written nothing when the time is past
	// the last frame.
	if st, statErr := os.Stat(out); statErr != nil || st.Size() == 0 {
		return fmt.Errorf("%w: there is no picture at that time", ErrUnreadable)
	}
	return nil
}

// TranscodeOptions shape the copy Transcode makes. The zero value is a 720p
// copy with no limits.
type TranscodeOptions struct {
	// MaxHeight is the tallest the copy may be; a smaller video keeps its
	// size. Default 720.
	MaxHeight int
	// MaxDuration cuts the copy off at this length. Zero means no limit.
	MaxDuration time.Duration
	// MaxBytes stops writing when the copy reaches this size. Zero means no
	// limit.
	MaxBytes int64
}

// Transcode writes a copy of a video to out as an MP4 that every current
// browser plays: H.264 video and AAC sound, with its index at the front so
// playback can start before the download ends. Everything else the file
// carried (subtitles, data tracks, and tags such as where it was filmed) is
// left out.
func (t *Tools) Transcode(ctx context.Context, in, contentType, out string, o TranscodeOptions) error {
	inArgs, err := input(in, contentType)
	if err != nil {
		return err
	}
	if o.MaxHeight <= 0 {
		o.MaxHeight = 720
	}
	args := append([]string{"-nostdin", "-v", "error"}, t.threadArgs()...)
	args = append(args, inArgs...)
	args = append(args,
		"-map", "0:v:0", "-map", "0:a:0?", "-sn", "-dn",
		"-map_metadata", "-1", "-map_chapters", "-1",
		// Leave out the lines that name the ffmpeg and encoder versions.
		"-fflags", "+bitexact", "-flags:v", "+bitexact", "-flags:a", "+bitexact",
		"-c:v", "libx264", "-preset", "veryfast", "-crf", "23", "-pix_fmt", "yuv420p",
		// x264 writes its version and settings into the stream unless told not to.
		"-bsf:v", "filter_units=remove_types=6",
		// Both sides must be even for H.264.
		"-vf", fmt.Sprintf("scale=-2:'min(%d,trunc(ih/2)*2)'", o.MaxHeight),
		"-c:a", "aac", "-b:a", "128k", "-ac", "2",
		"-movflags", "+faststart",
		"-threads", strconv.Itoa(t.threads))
	if o.MaxDuration > 0 {
		args = append(args, "-t", strconv.FormatFloat(o.MaxDuration.Seconds(), 'f', 3, 64))
	}
	if o.MaxBytes > 0 {
		args = append(args, "-fs", strconv.FormatInt(o.MaxBytes, 10))
	}
	args = append(args, "-f", "mp4", "-y", out)
	_, err = t.run(ctx, t.ffmpeg, args)
	return err
}

// run starts a program directly (no shell), waits for it, and returns what
// it printed. A failure that is the input's fault wraps ErrUnreadable.
func (t *Tools) run(ctx context.Context, program string, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, program, args...)
	// A parser of untrusted files gets none of the server's settings.
	cmd.Env = childEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &limited{max: 4 << 10, buf: &stderr}
	// After the context ends, give the program a moment to stop before the
	// wait gives up on its output.
	cmd.WaitDelay = 5 * time.Second
	err := cmd.Run()
	if err == nil {
		return stdout.Bytes(), nil
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("the video program was stopped: %w", context.Cause(ctx))
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if !inputsFault(exit.ExitCode()) {
			return nil, fmt.Errorf("the video program was ended from outside (out of memory, or stopped by hand): %s", lastLine(stderr.String()))
		}
		return nil, fmt.Errorf("%w: %s", ErrUnreadable, lastLine(stderr.String()))
	}
	return nil, fmt.Errorf("the video program could not be started: %w", err)
}

// inputsFault reports whether an exit code means "the program gave up on
// its input". A negative code means the program was ended by a signal,
// which is the machine's doing (out of memory, an operator), not the
// file's.
func inputsFault(exitCode int) bool { return exitCode >= 0 }

// childEnv is the environment ffmpeg runs with: where programs and
// libraries are found and where temp files go, and nothing else. The
// server's own environment holds its database address and keys.
func childEnv() []string {
	var env []string
	for _, name := range []string{"PATH", "Path", "SYSTEMROOT", "SystemRoot", "WINDIR", "TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE", "LD_LIBRARY_PATH"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// lastLine returns the last non-empty line of ffmpeg's messages, which is
// the one that says what went wrong.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	last := strings.ToValidUTF8(strings.TrimSpace(lines[len(lines)-1]), "?")
	if last == "" {
		return "ffmpeg gave no reason"
	}
	if r := []rune(last); len(r) > 300 {
		last = string(r[:300])
	}
	return last
}

// limited keeps only the last max bytes written to it.
type limited struct {
	max int
	buf *bytes.Buffer
}

// Write implements io.Writer.
func (l *limited) Write(p []byte) (int, error) {
	l.buf.Write(p)
	if extra := l.buf.Len() - l.max; extra > 0 {
		l.buf.Next(extra)
	}
	return len(p), nil
}
