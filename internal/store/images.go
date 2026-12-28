package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"strings"
	"time"

	ximage "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/poorants/saerok/internal/text"
)

// schemaV4 keeps small copies of pictures for reference. A document shows one
// with ![what it shows](image:<id>); the words are what a search finds.
const schemaV4 = `
CREATE TABLE images (
  id TEXT PRIMARY KEY,
  jpeg BLOB NOT NULL,
  width INTEGER NOT NULL, height INTEGER NOT NULL,
  author TEXT NOT NULL, added_at TEXT NOT NULL,
  unused_since TEXT
);
`

// A model reads layout, colour and nearly all text of a screen at this size.
// Smaller ones lose the text first; larger ones cost tokens and add little.
const (
	imageSide    = 768
	imageQuality = 70
	imageIDLen   = 12
)

const (
	// MaxImages is how many bytes all pictures may take together. Every backup
	// holds them again.
	MaxImages   = 100 << 20
	unusedDays  = 90
	maxPixels   = 60_000_000
	longestSide = 3 // times the shorter one
)

// ErrImage is a picture that cannot be taken as it is.
var ErrImage = errors.New("this picture cannot be kept")

// ImageHint stands where the words belong in a line that was just handed out.
const ImageHint = "what it shows"

// Line is what puts the picture into a document.
func (i Image) Line() string { return "![" + ImageHint + "](image:" + i.ID + ")" }

// Image is one picture, without its bytes.
type Image struct {
	ID          string `json:"id"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Bytes       int    `json:"bytes"`
	Author      string `json:"author"`
	AddedAt     string `json:"added_at"`
	UnusedSince string `json:"unused_since,omitempty"`
}

// shrink makes the copy that is kept. Nothing of the original file survives
// but its pixels, so neither does the place where a photo was taken.
func shrink(b []byte) ([]byte, image.Point, error) {
	var none image.Point
	c, _, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, none, fmt.Errorf("%w: it is not a PNG, JPEG, WebP or GIF file", ErrImage)
	}
	if c.Width < 1 || c.Height < 1 || c.Width > maxPixels/c.Height {
		return nil, none, fmt.Errorf("%w: it has too many pixels", ErrImage)
	}
	long, short := max(c.Width, c.Height), min(c.Width, c.Height)
	if long > imageSide && long > longestSide*short {
		return nil, none, fmt.Errorf("%w: at %d by %d nothing in it could be read once it is small; cut it into parts and add each", ErrImage, c.Width, c.Height)
	}
	src, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, none, fmt.Errorf("%w: %v", ErrImage, err)
	}
	size := image.Pt(c.Width, c.Height)
	if long > imageSide {
		size = image.Pt(max(1, (c.Width*imageSide+long/2)/long), max(1, (c.Height*imageSide+long/2)/long))
	}
	dst := image.NewRGBA(image.Rectangle{Max: size})
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src) // JPEG has no transparency
	ximage.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), ximage.Over, nil)
	var out bytes.Buffer
	err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: imageQuality})
	return out.Bytes(), size, err
}

// AddImage keeps a small copy of a picture and returns it. The same picture is
// kept once.
func (s *Store) AddImage(ctx context.Context, b []byte, author string) (Image, error) {
	small, size, err := shrink(b)
	if err != nil {
		return Image{}, err
	}
	out := Image{ID: hash(string(small))[:imageIDLen], Width: size.X, Height: size.Y, Bytes: len(small), Author: author, AddedAt: s.stamp()}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		if err := s.tidyImages(ctx, tx); err != nil {
			return err
		}
		var used int
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(sum(length(jpeg)), 0) FROM images WHERE id <> ?", out.ID).Scan(&used); err != nil {
			return err
		}
		if used+len(small) > MaxImages {
			return fmt.Errorf("%w: the pictures here have reached their limit of %d MB; take ones that are no longer needed out of their documents, and they are removed %d days later", ErrImage, MaxImages>>20, unusedDays)
		}
		// Not in a document yet, so its time runs from now.
		_, err := tx.ExecContext(ctx, `INSERT INTO images (id, jpeg, width, height, author, added_at, unused_since) VALUES (?,?,?,?,?,?,?)
			ON CONFLICT (id) DO UPDATE SET unused_since = excluded.unused_since`, out.ID, small, out.Width, out.Height, author, out.AddedAt, out.AddedAt)
		return err
	})
	return out, err
}

// ImageData returns a picture as JPEG.
func (s *Store) ImageData(ctx context.Context, id string) ([]byte, error) {
	var b []byte
	err := s.db.QueryRowContext(ctx, "SELECT jpeg FROM images WHERE id = ?", strings.TrimPrefix(id, "image:")).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		err = fmt.Errorf("%w: picture %s", ErrNotFound, id)
	}
	return b, err
}

// Images lists the pictures, the largest first.
func (s *Store) Images(ctx context.Context) ([]Image, error) {
	return listImages(ctx, s.db)
}

func listImages(ctx context.Context, q querier) ([]Image, error) {
	return collect(ctx, q, func(r *sql.Rows) (Image, error) {
		var i Image
		return i, r.Scan(&i.ID, &i.Width, &i.Height, &i.Bytes, &i.Author, &i.AddedAt, &i.UnusedSince)
	}, "SELECT id, width, height, length(jpeg), author, added_at, COALESCE(unused_since, '') FROM images ORDER BY length(jpeg) DESC, id")
}

// imageRefs says which documents show which pictures.
func imageRefs(ctx context.Context, q querier) (map[string][]string, error) {
	type doc struct{ path, body string }
	docs, err := collect(ctx, q, func(r *sql.Rows) (doc, error) {
		var d doc
		return d, r.Scan(&d.path, &d.body)
	}, "SELECT path, body FROM docs WHERE instr(body, '](image:') > 0 ORDER BY path")
	refs := map[string][]string{}
	for _, d := range docs {
		for _, i := range text.Images(d.body) {
			refs[i.ID] = append(refs[i.ID], d.path)
		}
	}
	return refs, err
}

// tidyImages notes since when a picture is in no document, and removes it once
// that is long ago. It runs when one is added, the only time space is needed.
func (s *Store) tidyImages(ctx context.Context, tx *sql.Tx) error {
	all, err := listImages(ctx, tx)
	if err != nil || len(all) == 0 {
		return err
	}
	refs, err := imageRefs(ctx, tx)
	if err != nil {
		return err
	}
	old := s.now().UTC().AddDate(0, 0, -unusedDays).Format(time.RFC3339)
	for _, i := range all {
		q := ""
		switch used := len(refs[i.ID]) > 0; {
		case used && i.UnusedSince != "":
			q = "UPDATE images SET unused_since = NULL WHERE id = ?"
		case used:
			continue
		case i.UnusedSince == "":
			if _, err := tx.ExecContext(ctx, "UPDATE images SET unused_since = ? WHERE id = ?", s.stamp(), i.ID); err != nil {
				return err
			}
			continue
		case i.UnusedSince < old:
			q = "DELETE FROM images WHERE id = ?"
		default:
			continue
		}
		if _, err := tx.ExecContext(ctx, q, i.ID); err != nil {
			return err
		}
	}
	return nil
}

// missingImages names the pictures in a body that are not here.
func missingImages(ctx context.Context, q querier, body string) ([]BrokenLink, error) {
	var out []BrokenLink
	for _, i := range text.Images(body) {
		var n int
		if err := q.QueryRowContext(ctx, "SELECT count(*) FROM images WHERE id = ?", i.ID).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			out = append(out, BrokenLink{To: "image:" + i.ID, Kind: "image"})
		}
	}
	return out, nil
}

// eraseImages removes the pictures that only this document ever showed, in any
// of its versions.
func eraseImages(ctx context.Context, tx *sql.Tx, id int64) error {
	bodies := func(where string) ([]string, error) {
		return collect(ctx, tx, scanString, "SELECT body FROM docs WHERE instr(body, '](image:') > 0 AND id "+where+
			" UNION ALL SELECT body FROM revisions WHERE instr(body, '](image:') > 0 AND doc_id "+where, id, id)
	}
	mine, err := bodies("= ?")
	if err != nil || len(mine) == 0 {
		return err
	}
	others, err := bodies("<> ?")
	if err != nil {
		return err
	}
	kept := map[string]bool{}
	for _, b := range others {
		for _, i := range text.Images(b) {
			kept[i.ID] = true
		}
	}
	for _, b := range mine {
		for _, i := range text.Images(b) {
			if !kept[i.ID] {
				var n int // one in the trash may come back
				if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM trash WHERE instr(doc, '](image:' || ? || ')') > 0", i.ID).Scan(&n); err != nil {
					return err
				}
				if n > 0 {
					continue
				}
				if _, err := tx.ExecContext(ctx, "DELETE FROM images WHERE id = ?", i.ID); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
