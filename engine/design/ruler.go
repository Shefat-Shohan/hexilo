package design

import (
	"image"
	"image/color"
	"image/draw"
	"strconv"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// Ruler returns a copy of img with a thin guide line and a y label every
// step px, so a model reading the image can give positions it can see
// instead of estimating them.
func Ruler(img *image.RGBA, step int) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	line := color.RGBA{255, 0, 200, 255}
	for y := step; y < b.Dy(); y += step {
		for x := 0; x < b.Dx(); x += 1 {
			if (x/6)%2 == 0 { // dashed, so it hides little of the design
				blend(out, x, y, line, 0.55)
			}
		}
		label(out, 4, y, strconv.Itoa(y))
	}
	return out
}

func blend(img *image.RGBA, x, y int, c color.RGBA, a float64) {
	i := img.PixOffset(x, y)
	img.Pix[i] = uint8(float64(img.Pix[i])*(1-a) + float64(c.R)*a)
	img.Pix[i+1] = uint8(float64(img.Pix[i+1])*(1-a) + float64(c.G)*a)
	img.Pix[i+2] = uint8(float64(img.Pix[i+2])*(1-a) + float64(c.B)*a)
}

// label draws text at 2x size in a white box whose top-left is at (x, y+2).
func label(img *image.RGBA, x, y int, text string) {
	small := image.NewRGBA(image.Rect(0, 0, 7*len(text)+4, 15))
	draw.Draw(small, small.Bounds(), image.NewUniform(color.RGBA{255, 0, 200, 255}), image.Point{}, draw.Src)
	d := font.Drawer{Dst: small, Src: image.NewUniform(color.White), Face: basicfont.Face7x13, Dot: fixed.P(2, 11)}
	d.DrawString(text)
	sb := small.Bounds()
	for sy := 0; sy < sb.Dy(); sy++ {
		for sx := 0; sx < sb.Dx(); sx++ {
			c := small.RGBAAt(sx, sy)
			for dy := 0; dy < 2; dy++ {
				for dx := 0; dx < 2; dx++ {
					px, py := x+2*sx+dx, y+2+2*sy+dy
					if image.Pt(px, py).In(img.Bounds()) {
						img.SetRGBA(px, py, c)
					}
				}
			}
		}
	}
}
