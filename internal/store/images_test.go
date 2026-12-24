package store

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func picture(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	m := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := range w {
		for y := range h / 2 { // the rest stays transparent
			m.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, m); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestImages(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	add := func(b []byte) Image {
		t.Helper()
		i, err := s.AddImage(ctx, b, "me")
		if err != nil {
			t.Fatal(err)
		}
		return i
	}
	red := add(picture(t, 1440, 900, color.RGBA{200, 0, 0, 255}))
	if red.Width != 768 || red.Height != 480 {
		t.Errorf("%d by %d", red.Width, red.Height)
	}
	if again := add(picture(t, 1440, 900, color.RGBA{200, 0, 0, 255})); again.ID != red.ID {
		t.Error("the same picture got another id")
	}
	b, err := s.ImageData(ctx, "image:"+red.ID)
	if err != nil {
		t.Fatal(err)
	}
	m, err := jpeg.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := m.At(300, 400).RGBA(); r < 0xf000 {
		t.Error("what was transparent is not white")
	}
	if small := add(picture(t, 40, 30, color.Black)); small.Width != 40 {
		t.Error("a small picture was enlarged")
	}
	for name, b := range map[string][]byte{"text": []byte("no picture"), "long page": picture(t, 300, 1200, color.Black)} {
		if _, err := s.AddImage(ctx, b, "me"); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}

	const p = "acme/web/resources/look.md"
	for _, alt := range []string{"", ImageHint} {
		if _, err := s.Put(ctx, p, "# Look\n!["+alt+"](image:"+red.ID+")", "me", "n"); err == nil {
			t.Errorf("a picture described as %q was taken", alt)
		}
	}
	res, err := s.Put(ctx, p, "# Look\n![A crimson checkout with one wide button](image:"+red.ID+")\n![Gone](image:000000000000)\n`![](image:111111111111)`", "me", "n")
	if err != nil || len(res.BrokenLinks) != 1 || res.BrokenLinks[0].To != "image:000000000000" {
		t.Errorf("%+v %v", res, err)
	}
	if i, err := s.Integrity(ctx); err != nil || len(i.BrokenLinks) != 1 || i.BrokenLinks[0].From != p {
		t.Errorf("%+v %v", i, err)
	}
	if r, err := s.Search(ctx, Query{Text: "crimson checkout"}); err != nil || len(r.Hits) != 1 {
		t.Errorf("not found by its description: %+v %v", r, err)
	}

	// The small one is in no document and goes; the red one stays.
	now = now.AddDate(0, 0, 91)
	blue := add(picture(t, 50, 50, color.RGBA{0, 0, 200, 255}))
	list, err := s.Images(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	for _, i := range list {
		if i.ID == red.ID && i.UnusedSince != "" {
			t.Error("a picture in use counts as unused")
		}
	}
	// Taken out of its document, it still has its full time.
	if _, err := s.Put(ctx, p, "# Look\nNothing.", "me", "n"); err != nil {
		t.Fatal(err)
	}
	now = now.AddDate(0, 0, 80)
	add(picture(t, 50, 50, color.RGBA{0, 0, 200, 255}))
	if _, err := s.ImageData(ctx, red.ID); err != nil {
		t.Error("removed too early:", err)
	}

	if _, _, err := s.Backup(ctx, t.TempDir(), 0); err != nil {
		t.Error(err)
	}
	// Erasing takes a picture that only a former version showed.
	if _, err := s.Put(ctx, "acme/web/resources/other.md", "# Other\n![Blue](image:"+blue.ID+")", "me", "n"); err != nil {
		t.Fatal(err)
	}
	if err := s.Erase(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImageData(ctx, red.ID); !errors.Is(err, ErrNotFound) {
		t.Error("an erased document left its picture:", err)
	}
	if _, err := s.ImageData(ctx, blue.ID); err != nil {
		t.Error("another document lost its picture:", err)
	}
	if _, err := s.db.Exec("UPDATE images SET jpeg = zeroblob(?)", MaxImages); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddImage(ctx, picture(t, 60, 60, color.Black), "me"); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Error("no limit:", err)
	}
	if _, _, err := s.Backup(ctx, t.TempDir(), 0); err == nil {
		t.Error("a damaged picture passed the check")
	}
}
