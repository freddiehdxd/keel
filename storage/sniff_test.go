package storage

import "testing"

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
