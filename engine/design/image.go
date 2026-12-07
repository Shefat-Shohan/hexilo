// Package design holds the image side of the image-to-website mission:
// decoding, cropping and resizing design images, and the visual match score
// between a section of the design and the same section of the rendered page.
package design

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
)

// Limits for an uploaded design.
const (
	MaxBytes  = 12 << 20
	MaxWidth  = 2400
	MaxHeight = 12000
	MinWidth  = 320
)

// ErrBadImage is an image the mission cannot use; its message is safe to show.
var ErrBadImage = errors.New("design: not a usable image")

// Decode reads a PNG or JPEG and checks its size.
func Decode(b []byte) (*image.RGBA, error) {
	if len(b) > MaxBytes {
		return nil, fmt.Errorf("%w: larger than %d MB", ErrBadImage, MaxBytes>>20)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("%w: PNG or JPEG only", ErrBadImage)
	}
	if format != "png" && format != "jpeg" {
		return nil, fmt.Errorf("%w: PNG or JPEG only, not %s", ErrBadImage, format)
	}
	if cfg.Width < MinWidth || cfg.Width > MaxWidth || cfg.Height < 100 || cfg.Height > MaxHeight {
		return nil, fmt.Errorf("%w: %dx%d px; the width must be %d to %d px and the height at most %d px",
			ErrBadImage, cfg.Width, cfg.Height, MinWidth, MaxWidth, MaxHeight)
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadImage, err)
	}
	return RGBA(img), nil
}

// DecodeAny decodes an image the engine made itself (a section crop or a
// render), which may be any size.
func DecodeAny(b []byte) (*image.RGBA, error) {
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadImage, err)
	}
	return RGBA(img), nil
}

// RGBA copies img into an RGBA image whose bounds start at (0,0).
func RGBA(img image.Image) *image.RGBA {
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	return out
}

// Crop returns the part of img inside r (clipped to the image).
func Crop(img image.Image, r image.Rectangle) *image.RGBA {
	r = r.Add(img.Bounds().Min).Intersect(img.Bounds())
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out
}

// Resize scales img to w×h by averaging the source pixels under each output
// pixel (good for shrinking, fine for small enlargements).
func Resize(img image.Image, w, h int) *image.RGBA {
	src := RGBA(img)
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	if sw == 0 || sh == 0 || w <= 0 || h <= 0 {
		return out
	}
	for y := 0; y < h; y++ {
		y0, y1 := y*sh/h, max((y+1)*sh/h, y*sh/h+1)
		for x := 0; x < w; x++ {
			x0, x1 := x*sw/w, max((x+1)*sw/w, x*sw/w+1)
			var r, g, b, a, n uint64
			for yy := y0; yy < y1 && yy < sh; yy++ {
				i := src.PixOffset(x0, yy)
				for xx := x0; xx < x1 && xx < sw; xx++ {
					r += uint64(src.Pix[i])
					g += uint64(src.Pix[i+1])
					b += uint64(src.Pix[i+2])
					a += uint64(src.Pix[i+3])
					n++
					i += 4
				}
			}
			if n > 0 {
				out.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(b / n), uint8(a / n)})
			}
		}
	}
	return out
}

// Fit shrinks img to at most maxW wide (never enlarges).
func Fit(img image.Image, maxW int) image.Image {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= maxW {
		return img
	}
	return Resize(img, maxW, max(1, h*maxW/w))
}

// PNG encodes img.
func PNG(img image.Image) []byte {
	var buf bytes.Buffer
	_ = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&buf, img)
	return buf.Bytes()
}

// JPEG encodes img (for model input: smaller than PNG for screenshots).
func JPEG(img image.Image, quality int) []byte {
	var buf bytes.Buffer
	_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality})
	return buf.Bytes()
}

// ---------- visual match ----------

// Match is how close a rendered section is to the design.
type Match struct {
	Score     float64 `json:"score"`     // 0..1, what the target is checked against
	Structure float64 `json:"structure"` // SSIM of the grey images: layout, text blocks, edges
	Color     float64 `json:"color"`     // colours, blurred
	Height    float64 `json:"height"`    // shorter/taller: 1 when the heights match
}

// Compare scores rendered against design. Both are scaled to the design's
// shape first, so the height difference is counted once, in Height.
func Compare(designImg, rendered image.Image) Match {
	dw, dh := designImg.Bounds().Dx(), designImg.Bounds().Dy()
	rw, rh := rendered.Bounds().Dx(), rendered.Bounds().Dy()
	if dw == 0 || dh == 0 || rw == 0 || rh == 0 {
		return Match{}
	}
	da, ra := float64(dh)/float64(dw), float64(rh)/float64(rw)
	m := Match{Height: math.Min(da, ra) / math.Max(da, ra)}

	const sw = 128
	sh := int(math.Round(sw * da))
	sh = min(max(sh, 8), 1024)
	m.Structure = ssim(gray(Resize(designImg, sw, sh)), gray(Resize(rendered, sw, sh)), sw, sh)

	const cw = 24
	ch := min(max(int(math.Round(cw*da)), 2), 200)
	m.Color = colorSim(Resize(designImg, cw, ch), Resize(rendered, cw, ch))

	m.Score = (0.55*m.Structure + 0.45*m.Color) * (0.5 + 0.5*m.Height)
	return m
}

func gray(img *image.RGBA) []float64 {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := make([]float64, w*h)
	for i := range out {
		p := img.Pix[i*4 : i*4+3]
		out[i] = 0.299*float64(p[0]) + 0.587*float64(p[1]) + 0.114*float64(p[2])
	}
	return out
}

// ssim is the mean structural similarity over 8×8 windows (step 4), clamped to 0..1.
func ssim(a, b []float64, w, h int) float64 {
	const win, step = 8, 4
	const c1, c2 = (0.01 * 255) * (0.01 * 255), (0.03 * 255) * (0.03 * 255)
	var sum float64
	n := 0
	for y := 0; y+win <= h; y += step {
		for x := 0; x+win <= w; x += step {
			var ma, mb float64
			for j := 0; j < win; j++ {
				for i := 0; i < win; i++ {
					k := (y+j)*w + x + i
					ma += a[k]
					mb += b[k]
				}
			}
			ma /= win * win
			mb /= win * win
			var va, vb, cov float64
			for j := 0; j < win; j++ {
				for i := 0; i < win; i++ {
					k := (y+j)*w + x + i
					da, db := a[k]-ma, b[k]-mb
					va += da * da
					vb += db * db
					cov += da * db
				}
			}
			va /= win*win - 1
			vb /= win*win - 1
			cov /= win*win - 1
			sum += ((2*ma*mb + c1) * (2*cov + c2)) / ((ma*ma + mb*mb + c1) * (va + vb + c2))
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return math.Max(0, math.Min(1, sum/float64(n)))
}

// colorSim is 1 minus the mean colour distance, scaled so that a clearly
// different palette scores low even when both images are mostly white.
func colorSim(a, b *image.RGBA) float64 {
	var d float64
	n := len(a.Pix) / 4
	for i := 0; i < n; i++ {
		pa, pb := a.Pix[i*4:i*4+3], b.Pix[i*4:i*4+3]
		dr, dg, db := float64(pa[0])-float64(pb[0]), float64(pa[1])-float64(pb[1]), float64(pa[2])-float64(pb[2])
		d += math.Sqrt(dr*dr+dg*dg+db*db) / 441.7 // max distance
	}
	return math.Max(0, 1-3*d/float64(n))
}
