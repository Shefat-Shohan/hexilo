package design

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"sort"
)

// Models guess positions and colours; pixels do not. These measurements
// correct the queen's reading (section edges) and give builders exact values.

// rowStat is one pixel row: its mean colour and how much it varies.
type rowStat struct {
	mean    [3]float64
	uniform bool
}

func rowStats(img *image.RGBA, y0, y1 int) []rowStat {
	b := img.Bounds()
	out := make([]rowStat, 0, y1-y0)
	for y := y0; y < y1; y++ {
		var sum, sq [3]float64
		n := 0.0
		for x := b.Min.X; x < b.Max.X; x += 2 {
			i := img.PixOffset(x, y)
			for c := 0; c < 3; c++ {
				v := float64(img.Pix[i+c])
				sum[c] += v
				sq[c] += v * v
			}
			n++
		}
		var r rowStat
		maxSD := 0.0
		for c := 0; c < 3; c++ {
			r.mean[c] = sum[c] / n
			maxSD = math.Max(maxSD, math.Sqrt(math.Max(sq[c]/n-r.mean[c]*r.mean[c], 0)))
		}
		r.uniform = maxSD < 4
		out = append(out, r)
	}
	return out
}

func colorDist(a, b [3]float64) float64 {
	return math.Sqrt((a[0]-b[0])*(a[0]-b[0]) + (a[1]-b[1])*(a[1]-b[1]) + (a[2]-b[2])*(a[2]-b[2]))
}

// SnapBoundary moves a section edge the queen guessed at y to the nearest
// real edge within window px: first a change of background between two
// plain rows, else the middle of the nearest plain gap. lo and hi bound the
// result (the neighbouring edges).
func SnapBoundary(img *image.RGBA, y, window, lo, hi int) int {
	b := img.Bounds()
	y0, y1 := max(y-window, lo+1, b.Min.Y+1), min(y+window, hi-1, b.Max.Y-1)
	if y1-y0 < 2 {
		return y
	}
	rows := rowStats(img, y0-1, y1+1) // rows[i] is y0-1+i
	at := func(yy int) rowStat { return rows[yy-y0+1] }
	best, bestD := -1, math.MaxInt
	for yy := y0; yy <= y1; yy++ {
		p, c := at(yy-1), at(yy)
		if p.uniform && c.uniform && colorDist(p.mean, c.mean) > 10 {
			if d := abs(yy - y); d < bestD {
				best, bestD = yy, d
			}
		}
	}
	if best >= 0 {
		return best
	}
	// No background change: cut through the nearest run of plain rows.
	for yy := y0; yy <= y1; yy++ {
		if !at(yy).uniform {
			continue
		}
		start := yy
		for yy <= y1 && at(yy).uniform {
			yy++
		}
		if yy-start < 6 {
			continue
		}
		mid := (start + yy) / 2
		if d := abs(mid - y); d < bestD {
			best, bestD = mid, d
		}
	}
	if best >= 0 {
		return best
	}
	return y
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// Measure is what the pixels of one section say.
type Measure struct {
	Background string   `json:"background"` // the most common colour
	Colors     []string `json:"colors"`     // other colours covering at least 1%, most first
	// The box around everything that is not background, in px of the section.
	ContentLeft   int `json:"content_left"`
	ContentRight  int `json:"content_right"`
	ContentTop    int `json:"content_top"`
	ContentBottom int `json:"content_bottom"`
}

// String is the measure as a line for a builder's prompt.
func (m Measure) String() string {
	return fmt.Sprintf("background %s; other colours (most used first) %v; content box x %d to %d (%d px wide), y %d to %d",
		m.Background, m.Colors, m.ContentLeft, m.ContentRight, m.ContentRight-m.ContentLeft, m.ContentTop, m.ContentBottom)
}

func hex(c [3]float64) string {
	return fmt.Sprintf("#%02x%02x%02x", uint8(math.Round(c[0])), uint8(math.Round(c[1])), uint8(math.Round(c[2])))
}

// MeasureSection finds a section's background, its main colours and where
// its content sits.
func MeasureSection(img *image.RGBA) Measure {
	b := img.Bounds()
	// Colours, in buckets of 8 levels per channel; each bucket keeps its mean.
	type bucket struct {
		n   int
		sum [3]float64
	}
	buckets := map[uint32]*bucket{}
	total := 0
	for y := b.Min.Y; y < b.Max.Y; y += 2 {
		for x := b.Min.X; x < b.Max.X; x += 2 {
			i := img.PixOffset(x, y)
			r, g, bl := img.Pix[i], img.Pix[i+1], img.Pix[i+2]
			k := uint32(r>>3)<<10 | uint32(g>>3)<<5 | uint32(bl>>3)
			bk := buckets[k]
			if bk == nil {
				bk = &bucket{}
				buckets[k] = bk
			}
			bk.n++
			bk.sum[0] += float64(r)
			bk.sum[1] += float64(g)
			bk.sum[2] += float64(bl)
			total++
		}
	}
	type col struct {
		c [3]float64
		n int
	}
	var cols []col
	for _, bk := range buckets {
		cols = append(cols, col{[3]float64{bk.sum[0] / float64(bk.n), bk.sum[1] / float64(bk.n), bk.sum[2] / float64(bk.n)}, bk.n})
	}
	sort.Slice(cols, func(i, j int) bool { return cols[i].n > cols[j].n })
	// Merge buckets that are the same colour split across a bucket edge.
	var merged []col
	for _, c := range cols {
		found := false
		for i := range merged {
			if colorDist(merged[i].c, c.c) < 14 {
				merged[i].n += c.n
				found = true
				break
			}
		}
		if !found {
			merged = append(merged, c)
		}
	}
	sort.SliceStable(merged, func(i, j int) bool { return merged[i].n > merged[j].n })
	m := Measure{}
	if len(merged) == 0 {
		return m
	}
	bg := merged[0].c
	m.Background = hex(bg)
	for _, c := range merged[1:] {
		if float64(c.n) < 0.01*float64(total) || len(m.Colors) >= 6 {
			continue
		}
		m.Colors = append(m.Colors, hex(c.c))
	}
	// Content box: pixels clearly unlike the background.
	left, right, top, bottom := b.Max.X, b.Min.X, b.Max.Y, b.Min.Y
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			i := img.PixOffset(x, y)
			if colorDist([3]float64{float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])}, bg) > 24 {
				left, right = min(left, x), max(right, x+1)
				top, bottom = min(top, y), max(bottom, y+1)
			}
		}
	}
	if right > left {
		m.ContentLeft, m.ContentRight = left-b.Min.X, right-b.Min.X
		m.ContentTop, m.ContentBottom = top-b.Min.Y, bottom-b.Min.Y
	}
	return m
}

// Nearest returns the colour from palette closest to c (a #rrggbb), if it
// is within dist; otherwise c.
func Nearest(c string, palette []string, dist float64) string {
	v, ok := parseHex(c)
	if !ok {
		return c
	}
	best, bestD := c, dist
	for _, p := range palette {
		if pv, ok := parseHex(p); ok {
			if d := colorDist(v, pv); d < bestD {
				best, bestD = p, d
			}
		}
	}
	return best
}

func parseHex(s string) ([3]float64, bool) {
	var r, g, b uint8
	if len(s) != 7 || s[0] != '#' {
		return [3]float64{}, false
	}
	if _, err := fmt.Sscanf(s, "#%02x%02x%02x", &r, &g, &b); err != nil {
		return [3]float64{}, false
	}
	return [3]float64{float64(r), float64(g), float64(b)}, true
}

// ParseColor reads a #rrggbb colour.
func ParseColor(s string) (color.RGBA, bool) {
	v, ok := parseHex(s)
	return color.RGBA{uint8(v[0]), uint8(v[1]), uint8(v[2]), 255}, ok
}

// Far reports whether two colours differ by more than d.
func Far(a, b color.RGBA, d float64) bool {
	return colorDist([3]float64{float64(a.R), float64(a.G), float64(a.B)}, [3]float64{float64(b.R), float64(b.G), float64(b.B)}) > d
}

// InkBox is the box around every pixel that is not white.
func InkBox(img *image.RGBA) image.Rectangle {
	b := img.Bounds()
	box := image.Rectangle{}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if c := img.RGBAAt(x, y); c.R < 128 {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box
}
