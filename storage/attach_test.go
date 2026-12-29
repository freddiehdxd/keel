package storage

import (
	"bytes"
	"context"
	"errors"
	"testing"
)

func TestDownloadGivesTheOriginalBytes(t *testing.T) {
	h := newHarness(t)
	data := pdf(5000, "download")
	res, _ := h.store(7, "doc", "a.pdf", data)
	var got bytes.Buffer
	if err := h.s.Download(context.Background(), res.File.ID, &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), data) {
		t.Fatalf("downloaded %d bytes that differ from the %d uploaded", got.Len(), len(data))
	}
	if err := h.s.Download(context.Background(), "aaaaaaaaaaaaaaaaaaaaaaaaaa", &got); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing file: %v", err)
	}
}

func TestAttachAddsAVariantMadeElsewhere(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	res, _ := h.store(7, "doc", "a.pdf", pdf(2000, "attach"))
	id := res.File.ID

	// A small one is stored in one piece, a big one as a stream.
	small := picture(8, 8)
	if err := h.s.Attach(ctx, id, FileVariant{Name: "poster", ContentType: "image/png", Width: 8, Height: 8}, bytes.NewReader(small), int64(len(small))); err != nil {
		t.Fatal(err)
	}
	old := attachInMemory
	attachInMemory = 1 << 10
	defer func() { attachInMemory = old }()
	big := pdf(50_000, "big copy")
	if err := h.s.Attach(ctx, id, FileVariant{Name: "copy", ContentType: "application/pdf"}, bytes.NewReader(big), int64(len(big))); err != nil {
		t.Fatal(err)
	}

	f, err := h.s.File(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Variants) != 2 {
		t.Fatalf("variants: %+v", f.Variants)
	}
	for name, want := range map[string][]byte{"poster": small, "copy": big} {
		link, err := h.s.URL(f, URLOptions{Variant: name})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if status, _, body := h.fetch(link); status != 200 || !bytes.Equal(body, want) {
			t.Fatalf("%s: status %d, %d bytes; want %d bytes", name, status, len(body), len(want))
		}
	}

	// Attaching again under the same name replaces it.
	again := picture(4, 4)
	if err := h.s.Attach(ctx, id, FileVariant{Name: "poster", ContentType: "image/png", Width: 4, Height: 4}, bytes.NewReader(again), int64(len(again))); err != nil {
		t.Fatal(err)
	}
	f, _ = h.s.File(ctx, id)
	if len(f.Variants) != 2 {
		t.Fatalf("variants after replacing: %+v", f.Variants)
	}

	// Deleting the file removes what was attached.
	if err := h.s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	var left int
	h.pool.QueryRow(ctx, `select count(*) from keel.file_variants`).Scan(&left)
	if left != 0 {
		t.Fatalf("%d variant rows left after deleting the file", left)
	}
}

func TestAttachRefusals(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	res, _ := h.store(7, "doc", "a.pdf", pdf(2000, "refuse"))
	data := picture(4, 4)
	for name, tc := range map[string]struct {
		id   string
		v    FileVariant
		size int64
	}{
		"bad name":     {res.File.ID, FileVariant{Name: "../x", ContentType: "image/png"}, int64(len(data))},
		"unknown type": {res.File.ID, FileVariant{Name: "x", ContentType: "application/x-msdownload"}, int64(len(data))},
		"empty":        {res.File.ID, FileVariant{Name: "x", ContentType: "image/png"}, 0},
	} {
		if err := h.s.Attach(ctx, tc.id, tc.v, bytes.NewReader(data), tc.size); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := h.s.Attach(ctx, "aaaaaaaaaaaaaaaaaaaaaaaaaa", FileVariant{Name: "x", ContentType: "image/png"}, bytes.NewReader(data), int64(len(data))); !errors.Is(err, ErrNotFound) {
		t.Errorf("a missing file: %v", err)
	}
	// A reader that holds less than it claims.
	if err := h.s.Attach(ctx, res.File.ID, FileVariant{Name: "short", ContentType: "image/png"}, bytes.NewReader(data), int64(len(data))+10); err == nil {
		t.Error("a short reader was accepted")
	}
}

func TestStreamingThroughPartsWorksAgainstR2(t *testing.T) {
	d, srv := fakeR2(t)
	srv.MinPart = 1 << 10
	ctx := context.Background()
	data := pdf(10_000, "through parts")
	if err := putThroughParts(ctx, d, srv.Client(), Private, "derived/x.pdf", "application/pdf", bytes.NewReader(data), int64(len(data)), 4<<10); err != nil {
		t.Fatal(err)
	}
	obj, err := d.Head(ctx, Private, "derived/x.pdf")
	if err != nil || obj.Size != int64(len(data)) || obj.ContentType != "application/pdf" {
		t.Fatalf("Head = %+v, %v", obj, err)
	}
	rc, err := d.Read(ctx, Private, "derived/x.pdf", 0, -1)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	var got bytes.Buffer
	got.ReadFrom(rc)
	if !bytes.Equal(got.Bytes(), data) {
		t.Fatal("the stored object differs from what was sent")
	}
	if n := srv.Uploads(); n != 0 {
		t.Errorf("%d unfinished upload(s) left behind", n)
	}

	// A reader that ends early leaves nothing behind.
	if err := putThroughParts(ctx, d, srv.Client(), Private, "derived/y.pdf", "application/pdf", bytes.NewReader(data[:5000]), int64(len(data)), 4<<10); err == nil {
		t.Fatal("a short reader was accepted")
	}
	if _, err := d.Head(ctx, Private, "derived/y.pdf"); !errors.Is(err, ErrNotFound) {
		t.Errorf("an object exists after a failed upload: %v", err)
	}
	if n := srv.Uploads(); n != 0 {
		t.Errorf("%d unfinished upload(s) left behind after a failure", n)
	}
}

func TestDiskStoresAStreamInOnePiece(t *testing.T) {
	d, _ := newDisk(t)
	ctx := context.Background()
	data := pdf(30_000, "stream")
	if err := d.putStream(ctx, Private, "derived/z.pdf", "application/pdf", bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	obj, err := d.Head(ctx, Private, "derived/z.pdf")
	if err != nil || obj.Size != int64(len(data)) || obj.ContentType != "application/pdf" {
		t.Fatalf("Head = %+v, %v", obj, err)
	}
	// A reader that holds more or less than it claims stores nothing.
	for _, size := range []int64{int64(len(data)) - 1, int64(len(data)) + 1} {
		if err := d.putStream(ctx, Private, "derived/w.pdf", "application/pdf", bytes.NewReader(data), size); err == nil {
			t.Errorf("size %d accepted for %d bytes", size, len(data))
		}
		if _, err := d.Head(ctx, Private, "derived/w.pdf"); !errors.Is(err, ErrNotFound) {
			t.Errorf("an object exists after a failed store: %v", err)
		}
	}
	if err := d.putStream(ctx, Private, "../escape", "application/pdf", bytes.NewReader(data), int64(len(data))); err == nil {
		t.Error("a key outside the folder was accepted")
	}
}
