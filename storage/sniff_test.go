package storage

import (
	"strings"
	"testing"
)

func TestDetect(t *testing.T) {
	pad := func(s string) []byte { return append([]byte(s), make([]byte, 64)...) }
	cases := []struct {
		name string
		head []byte
		want string
	}{
		{"JPEG", pad("\xff\xd8\xff\xe0\x00\x10JFIF"), "image/jpeg"},
		{"PNG", pad("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "image/png"},
		{"GIF", pad("GIF89a\x01\x00\x01\x00"), "image/gif"},
		{"WebP", pad("RIFF\x24\x00\x00\x00WEBPVP8 "), "image/webp"},
		{"WAV is not WebP", pad("RIFF\x24\x00\x00\x00WAVEfmt "), "audio/wav"},
		{"PDF", pad("%PDF-1.7\n"), "application/pdf"},
		{"MP4 isom", pad("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2"), "video/mp4"},
		{"MP4 mp42", pad("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), "video/mp4"},
		{"QuickTime", pad("\x00\x00\x00\x14ftypqt  \x00\x00\x00\x00qt  "), "video/quicktime"},
		{"old QuickTime starting with moov", pad("\x00\x00\x0c\x00moov\x00\x00\x00\x6cmvhd"), "video/quicktime"},
		{"old QuickTime starting with mdat", pad("\x00\x01\x00\x00mdat"), "video/quicktime"},
		{"old QuickTime starting with wide", pad("\x00\x00\x00\x08wide\x00\x01\x00\x00mdat"), "video/quicktime"},
		{"old QuickTime starting with free", pad("\x00\x00\x00\x08free\x00\x01\x00\x00mdat"), "video/quicktime"},
		{"WebM", pad("\x1a\x45\xdf\xa3\x9f\x42\x86\x81\x01\x42\xf7\x81\x01\x42\x82\x84webm"), "video/webm"},
		{"Matroska is not WebM", pad("\x1a\x45\xdf\xa3\xa3\x42\x86\x81\x01\x42\x82\x88matroska"), "video/x-matroska"},
		{"HEIC", pad("\x00\x00\x00\x18ftypheic\x00\x00\x00\x00mif1heic"), "image/heic"},
		{"M4A audio", pad("\x00\x00\x00\x20ftypM4A \x00\x00\x00\x00M4A mp42"), "audio/mp4"},
		{"HTML", pad("<!DOCTYPE html><html><script>alert(1)</script>"), ""},
		{"SVG", pad(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`), ""},
		{"HTML hiding behind a PNG name", pad("<html>"), ""},
		{"plain text", pad("hello, world"), ""},
		{"empty", nil, ""},
		{"too short to tell", []byte("\xff\xd8"), ""},
		{"ftyp cut short", []byte("\x00\x00\x00\x18ftypis"), ""},
	}
	for _, c := range cases {
		if got := Detect(c.head); got != c.want {
			t.Errorf("%s: Detect = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestEveryListedTypeHasAnExtension(t *testing.T) {
	for _, list := range [][]string{Images, Video, PDF} {
		for _, typ := range list {
			if Extension(typ) == "" {
				t.Errorf("%s has no extension", typ)
			}
		}
	}
	if Extension("text/html") != "" || Extension("") != "" {
		t.Error("an unknown type got an extension")
	}
}

// A file is only taken for a video when its first box looks like one. The
// bytes a format leaves free must not be enough to pass for another format:
// a Windows program can hold "ftyp" or "mdat" at bytes 4 to 7, and a script
// can start with a comment that spells an old QuickTime atom.
func TestDetectIsNotFooledByFreeBytes(t *testing.T) {
	pad := func(s string) []byte { return append([]byte(s), make([]byte, 200)...) }
	cases := map[string][]byte{
		"a program with ftyp in its header":  pad("MZ\x90\x00ftypisom\x00\x00\x02\x00isomiso2"),
		"a program with mdat in its header":  pad("MZ\x90\x00mdat"),
		"a page whose comment spells free":   pad("<!--free--><script>alert(1)</script>"),
		"a batch file whose comment is skip": pad("rem skip\r\ncalc.exe"),
		"a script whose comment spells moov": pad("#!/b/moov\nrm -rf ~"),
		"an ftyp box too small to be one":    pad("\x00\x00\x00\x04ftypisom"),
	}
	for name, head := range cases {
		// Each of these files is 208 bytes long.
		if got := detect(head, int64(len(head))); got != "" {
			t.Errorf("%s was taken for %s", name, got)
		}
	}
	// Real ones still pass, whatever the size of the file.
	real := map[string]string{
		"\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2":     "video/mp4",
		"\x00\x00\x00\x08wide\x00\x00\x10\x00mdat":             "video/quicktime",
		"\x00\x00\x00\x6cmoov\x00\x00\x00\x6cmvhd":             "video/quicktime",
		"\x00\x00\x00\x01mdat\x00\x00\x00\x01\x00\x00\x00\x00": "video/quicktime", // a 64-bit size follows
	}
	for head, want := range real {
		if got := detect(pad(head), 1<<30); got != want {
			t.Errorf("%q: detect = %q, want %q", head[:8], got, want)
		}
	}
	// A media box cannot be larger than the file it is in.
	big := pad("\x00\x10\x00\x00mdat")
	if got := detect(big, int64(len(big))); got != "" {
		t.Errorf("a box of 1 MiB in a file of 207 bytes was taken for %s", got)
	}
	if got := detect(big, 2<<20); got != "video/quicktime" {
		t.Errorf("a box of 1 MiB in a file of 2 MiB: %q", got)
	}
}

func TestFitName(t *testing.T) {
	cases := []struct{ name, typ, want string }{
		{"holiday.mp4", "video/mp4", "holiday.mp4"},
		{"holiday.M4V", "video/mp4", "holiday.M4V"},
		{"photo.jpeg", "image/jpeg", "photo.jpeg"},
		{"setup.exe", "video/mp4", "setup.exe.mp4"},
		{"page.html", "application/pdf", "page.html.pdf"},
		{"really a png.jpg", "image/png", "really a png.jpg.png"},
		{"no extension", "application/pdf", "no extension.pdf"},
		{"clip.mov", "video/mp4", "clip.mov.mp4"},
	}
	for _, c := range cases {
		if got := fitName(c.name, c.typ); got != c.want {
			t.Errorf("fitName(%q, %q) = %q, want %q", c.name, c.typ, got, c.want)
		}
	}
	long := fitName(strings.Repeat("a", 200), "application/pdf")
	if len([]rune(long)) != 200 || !strings.HasSuffix(long, ".pdf") {
		t.Errorf("a long name became %d characters ending %q", len([]rune(long)), long[len(long)-6:])
	}
}
