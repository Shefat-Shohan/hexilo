package design

import (
	"errors"
	"image"
	"image/color"
	"image/draw"
	"testing"
)

// page draws a fake section: a background, a dark title bar and a button.
func page(w, h int, bg, btn color.RGBA, shift int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{bg}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(40, 30+shift, w/2, 60+shift), &image.Uniform{color.RGBA{20, 20, 20, 255}}, image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(40, 100+shift, 200, 140+shift), &image.Uniform{btn}, image.Point{}, draw.Src)
	return img
}

func TestCompare(t *testing.T) {
	white, brown := color.RGBA{250, 247, 240, 255}, color.RGBA{120, 70, 30, 255}
	d := page(1200, 300, white, brown, 0)

	same := Compare(d, d)
	near := Compare(d, page(1200, 300, white, brown, 4))                        // 4 px lower
	taller := Compare(d, page(1200, 420, white, brown, 0))                      // 40% taller
	wrong := Compare(d, page(1200, 300, color.RGBA{20, 40, 90, 255}, white, 0)) // other palette
	empty := Compare(d, page(1200, 300, white, white, 200))                     // nothing where it should be
	t.Logf("same %+v\nnear %+v\ntaller %+v\nwrong %+v\nempty %+v", same, near, taller, wrong, empty)

	if same.Score < 0.999 {
		t.Fatalf("identical: %v", same.Score)
	}
	if near.Score < 0.85 || near.Score >= same.Score {
		t.Fatalf("near: %v", near.Score)
	}
	if !(taller.Score < near.Score && wrong.Score < 0.6 && empty.Score < near.Score) {
		t.Fatalf("taller %v, wrong %v, empty %v should score below near %v", taller.Score, wrong.Score, empty.Score, near.Score)
	}
}

func TestDecodeChecksSize(t *testing.T) {
	if _, err := Decode(PNG(page(200, 300, color.RGBA{}, color.RGBA{}, 0))); !errors.Is(err, ErrBadImage) {
		t.Fatalf("too narrow: %v", err)
	}
	img, err := Decode(JPEG(page(800, 600, color.RGBA{255, 255, 255, 255}, color.RGBA{0, 0, 0, 255}, 0), 90))
	if err != nil || img.Bounds().Dx() != 800 {
		t.Fatalf("jpeg: %v", err)
	}
	if _, err := Decode([]byte("<svg/>")); !errors.Is(err, ErrBadImage) {
		t.Fatalf("svg: %v", err)
	}
	if c := Crop(img, image.Rect(700, 500, 900, 700)); c.Bounds().Dx() != 100 || c.Bounds().Dy() != 100 {
		t.Fatalf("crop clipped to %v", c.Bounds())
	}
}
