package swarm

import (
	"context"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strings"

	"hexilo/engine/design"
)

// The queen names fonts from memory; the pixels decide. The page's main
// heading and a body paragraph are drawn in every available font at a few
// sizes, wrapped at the design's column width with its line spacing, and
// compared with the design as black ink on white. The closest drawing wins.

// textBlock is a run of text lines in the design and the words in it (from
// the queen's reading).
type textBlock struct {
	text  string
	ink   *image.RGBA // the lines, as black ink on white, cut to the ink
	width int         // the column the lines wrap in
	h     int         // the tallest line's ink height
	pitch float64     // distance between line tops
	lines int
}

// textBlocks finds the main heading (the first big text on the page)
// and the first body paragraph (lines 12 to 24 px tall, at least two).
func textBlocks(d *Design, src *image.RGBA) (head, body *textBlock) {
	for _, s := range d.Sections {
		if len(s.Text) == 0 || s.Kind == "nav" || s.Kind == "footer" {
			continue
		}
		crop := design.Crop(src, image.Rect(0, s.Top, d.Width, s.Bottom))
		for _, row := range design.Layout(crop, s.Measure.Background) {
			for _, c := range row.Columns {
				for i := 0; i < len(c.Lines); {
					// A group: consecutive text lines of about the same height.
					first := c.Lines[i]
					h := first.Bottom - first.Top
					j := i + 1
					for j < len(c.Lines) {
						lh := c.Lines[j].Bottom - c.Lines[j].Top
						if lh*4 < h*3 || lh*3 > h*4 || c.Lines[j].Top-c.Lines[j-1].Bottom > 2*h {
							break
						}
						h = max(h, lh)
						j++
					}
					group := c.Lines[i:j]
					i = j
					if h < 10 || h > 130 || first.Right-first.Left < 2*h {
						continue // a picture or a shape, not text
					}
					tb := &textBlock{h: h, width: c.Right - c.Left, lines: len(group)}
					box := image.Rect(group[0].Left, group[0].Top, group[0].Right, group[0].Bottom)
					for _, l := range group[1:] {
						box = box.Union(image.Rect(l.Left, l.Top, l.Right, l.Bottom))
					}
					tb.pitch = float64(h) * 1.25
					if len(group) > 1 {
						tb.pitch = float64(group[len(group)-1].Top-group[0].Top) / float64(len(group)-1)
					}
					tb.ink = inkOnly(design.Crop(crop, box), s.Measure.Background)
					if inkDensity(tb.ink) > 0.5 {
						continue // a filled box (a button), not text
					}
					switch {
					case h >= 26 && head == nil: // the first big text in reading order is the heading
						tb.text = s.Text[0]
						head = tb
					case h >= 12 && h <= 24 && len(group) >= 2 && body == nil && len(s.Text) > 1:
						tb.text = s.Text[1]
						body = tb
					}
				}
			}
		}
	}
	return head, body
}

// inkOnly turns everything unlike the background black and the rest white.
func inkOnly(img image.Image, background string) *image.RGBA {
	bg, _ := design.ParseColor(background)
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	src := design.RGBA(img)
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := src.RGBAAt(x, y)
			if design.Far(c, bg, 60) {
				out.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
			} else {
				out.SetRGBA(x, y, color.RGBA{255, 255, 255, 255})
			}
		}
	}
	return out
}

// pickFonts sets the heading font (and weight) and the body font to the
// ones that draw the design's text most like the design.
func (e *Engine) pickFonts(ctx context.Context, d *Design, src *image.RGBA) error {
	head, body := textBlocks(d, src)
	type cand struct {
		font   string
		weight int
		size   float64
		wrap   int // the column width the text wraps in
		block  *textBlock
		left   int // in the drawing
		top    int
		height int
	}
	var cands []cand
	var page strings.Builder
	page.WriteString(`<!doctype html><html><head><meta charset="utf-8"><style>body{margin:0;background:#fff;color:#000}div.c{position:absolute;overflow:hidden}</style></head><body>`)
	colW := 0
	for _, tb := range []*textBlock{head, body} {
		if tb != nil {
			colW = max(colW, tb.width*108/100+6)
		}
	}
	ys := [2]int{20, 20} // two columns keep the drawing short
	for _, tb := range []*textBlock{head, body} {
		if tb == nil || strings.TrimSpace(tb.text) == "" {
			continue
		}
		for _, f := range fonts {
			if f == "Noto Sans Bengali" || f == "Liberation Mono" {
				continue
			}
			weights := []int{400, 700}
			if tb == body {
				weights = []int{400}
			}
			for _, wt := range weights {
				// Ink height is 0.75 to 1 of the font size, by font and by
				// which letters the lines have; small steps, because one size
				// too big or small wraps the lines differently.
				// The column is at least as wide as its widest line, and
				// narrower than that plus the next word.
				for _, k := range []float64{1.02, 0.98, 0.94, 0.90, 0.86, 0.82, 0.78, 0.74} {
					for _, wrap := range []int{tb.width + 6, tb.width*108/100 + 6} {
						size := float64(tb.h) / k
						height := int(tb.pitch*float64(tb.lines+1)) + 40
						col := 0
						if ys[1] < ys[0] {
							col = 1
						}
						left, top := 20+col*(colW+40), ys[col]
						fmt.Fprintf(&page, `<div class="c" style="left:%dpx;top:%dpx;width:%dpx;height:%dpx;font-family:'%s';font-weight:%d;font-size:%.1fpx;line-height:%.1fpx">%s</div>`,
							left, top, wrap, height, f, wt, size, tb.pitch, html.EscapeString(tb.text))
						cands = append(cands, cand{f, wt, size, wrap, tb, left, top, height})
						ys[col] += height + 20
					}
				}
			}
		}
	}
	if len(cands) == 0 {
		return errors.New("no heading or paragraph to compare")
	}
	fmt.Fprintf(&page, `<div data-section="1" style="position:absolute;top:%dpx;height:1px;width:1px"></div></body></html>`, max(ys[0], ys[1]))
	shot, err := e.Shooter.Shoot(ctx, map[string][]byte{"index.html": []byte(page.String())}, 2*(colW+40)+20, false)
	if err != nil {
		return err
	}
	img, err := design.DecodeAny(shot.PNG)
	if err != nil {
		return err
	}
	best := map[*textBlock]int{}
	score := make([]float64, len(cands))
	for i, c := range cands {
		cell := design.Crop(img, image.Rect(c.left, c.top, c.left+c.wrap, c.top+c.height))
		ink := inkOnly(cell, "#ffffff")
		box := design.InkBox(ink)
		if box.Empty() {
			continue
		}
		score[i] = lineMatch(inkLines(c.block.ink), inkLines(design.RGBA(design.Crop(ink, box))))
		if dir := os.Getenv("FONT_DEBUG"); dir != "" {
			kind := "body"
			if c.block == head {
				kind = "head"
			}
			_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%s_%03d_%s_%d_%.0f_%.3f.png", kind, int(score[i]*1000), strings.ReplaceAll(c.font, " ", ""), c.weight, c.size, score[i])), design.PNG(design.Crop(ink, box)), 0o644)
			_ = os.WriteFile(filepath.Join(dir, kind+"_design.png"), design.PNG(c.block.ink), 0o644)
		}
		if j, ok := best[c.block]; !ok || score[i] > score[j] {
			best[c.block] = i
		}
	}
	if i, ok := best[head]; ok && head != nil && score[i] > 0.8 {
		d.Tokens.FontHeading, d.Tokens.HeadingWeight = cands[i].font, cands[i].weight
	}
	if i, ok := best[body]; ok && body != nil && score[i] > 0.8 {
		d.Tokens.FontBody = cands[i].font
	}
	return nil
}

func inkDensity(img *image.RGBA) float64 {
	b := img.Bounds()
	n := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.RGBAAt(x, y).R < 128 {
				n++
			}
		}
	}
	return float64(n) / float64(max(b.Dx()*b.Dy(), 1))
}

// inkLines returns the width and height of each line of black ink.
func inkLines(img *image.RGBA) [][2]int {
	b := img.Bounds()
	var out [][2]int
	in, top, left, right := false, 0, 0, 0
	for y := b.Min.Y; y <= b.Max.Y; y++ {
		l, r := b.Max.X, b.Min.X
		if y < b.Max.Y {
			for x := b.Min.X; x < b.Max.X; x++ {
				if img.RGBAAt(x, y).R < 128 {
					l, r = min(l, x), max(r, x+1)
				}
			}
		}
		switch {
		case r > l && !in:
			in, top, left, right = true, y, l, r
		case r > l:
			left, right = min(left, l), max(right, r)
		case in:
			if y-top >= 4 {
				out = append(out, [2]int{right - left, y - top})
			}
			in = false
		}
	}
	return out
}

// lineMatch scores how alike two sets of lines are: 0 when the text wraps
// into a different number of lines, else 1 minus the mean relative
// difference of the lines' widths and heights.
func lineMatch(want, got [][2]int) float64 {
	if len(want) == 0 || len(want) != len(got) {
		return 0
	}
	diff := 0.0
	for i := range want {
		diff += math.Abs(float64(got[i][0]-want[i][0])) / float64(want[i][0])
		diff += math.Abs(float64(got[i][1]-want[i][1])) / float64(want[i][1])
	}
	return math.Max(0, 1-diff/float64(2*len(want)))
}
