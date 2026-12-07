package design

import (
	"fmt"
	"image"
	"strings"
)

// Layout from pixels: rows of content, the blocks side by side in each row,
// and the lines inside each block. Builders get the design's layout as exact
// numbers, and the diff compares it with the render's.

// Block is a box of content found in the pixels.
type Block struct{ Left, Top, Right, Bottom int }

// Row is a horizontal band of content and the blocks side by side in it.
type Row struct {
	Block
	Columns []Column
}

// Column is one block in a row, with the lines inside it (text lines,
// buttons, pictures), found with smaller gaps.
type Column struct {
	Block
	Lines []Block
}

// Layout finds the rows of content in a section (bands of pixels unlike the
// background, split by gaps of at least 10 px), the columns in each row
// (split by gaps of at least 18 px) and the lines in each column.
func Layout(img *image.RGBA, background string) []Row {
	bg, ok := parseHex(background)
	if !ok {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	ink := func(x, y int) bool {
		i := img.PixOffset(b.Min.X+x, b.Min.Y+y)
		return colorDist([3]float64{float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])}, bg) > 24
	}
	rowInk := make([]bool, h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x += 2 {
			if ink(x, y) {
				rowInk[y] = true
				break
			}
		}
	}
	var rows []Row
	for _, r := range runs(rowInk, 10) {
		colInk := make([]bool, w)
		for x := 0; x < w; x++ {
			for y := r[0]; y < r[1]; y += 2 {
				if ink(x, y) {
					colInk[x] = true
					break
				}
			}
		}
		row := Row{Block: Block{Top: r[0], Bottom: r[1], Left: w, Right: 0}}
		// Word spaces in large text are wide: a short row (one line of text)
		// splits into blocks only at gaps much wider than its words'.
		gap := 18
		if h := r[1] - r[0]; h < 90 {
			gap = max(18, h*7/10)
		}
		for _, c := range runs(colInk, gap) {
			row.Columns = append(row.Columns, Column{Block: Block{Left: c[0], Right: c[1], Top: r[0], Bottom: r[1]}})
			row.Left, row.Right = min(row.Left, c[0]), max(row.Right, c[1])
		}
		if len(row.Columns) > 8 { // a line of words: one block
			row.Columns = []Column{{Block: row.Block}}
		}
		for i := range row.Columns {
			c := row.Columns[i].Block
			// A panel (a card, a button bar) is read against its own colour,
			// a few px in from its edges.
			if pc, share := dominant(img, c); share > 0.5 && colorDist(pc, bg) > 24 && c.Right-c.Left > 24 && c.Bottom-c.Top > 24 {
				inner := func(x, y int) bool {
					i := img.PixOffset(b.Min.X+x, b.Min.Y+y)
					return colorDist([3]float64{float64(img.Pix[i]), float64(img.Pix[i+1]), float64(img.Pix[i+2])}, pc) > 24
				}
				in := Block{Left: c.Left + 4, Top: c.Top + 4, Right: c.Right - 4, Bottom: c.Bottom - 4}
				row.Columns[i].Lines = lines(inner, in)
				continue
			}
			row.Columns[i].Lines = lines(ink, c)
		}
		rows = append(rows, row)
		if len(rows) >= 12 {
			break
		}
	}
	return rows
}

// dominant returns the most common colour in a block and its share.
func dominant(img *image.RGBA, blk Block) ([3]float64, float64) {
	b := img.Bounds()
	counts := map[[3]uint8]int{}
	n := 0
	for y := blk.Top; y < blk.Bottom; y += 3 {
		for x := blk.Left; x < blk.Right; x += 3 {
			i := img.PixOffset(b.Min.X+x, b.Min.Y+y)
			counts[[3]uint8{img.Pix[i] &^ 7, img.Pix[i+1] &^ 7, img.Pix[i+2] &^ 7}]++
			n++
		}
	}
	var best [3]uint8
	bn := 0
	for k, v := range counts {
		if v > bn {
			best, bn = k, v
		}
	}
	if n == 0 {
		return [3]float64{}, 0
	}
	c := [3]float64{float64(best[0]) + 4, float64(best[1]) + 4, float64(best[2]) + 4}
	near := 0
	for k, v := range counts {
		if colorDist([3]float64{float64(k[0]) + 4, float64(k[1]) + 4, float64(k[2]) + 4}, c) < 16 {
			near += v
		}
	}
	return c, float64(near) / float64(n)
}

// lines splits a block into lines of ink (gaps of 4 px or more), each with
// its own left and right edge.
func lines(ink func(x, y int) bool, b Block) []Block {
	on := make([]bool, b.Bottom-b.Top)
	for y := b.Top; y < b.Bottom; y++ {
		for x := b.Left; x < b.Right; x++ {
			if ink(x, y) {
				on[y-b.Top] = true
				break
			}
		}
	}
	var out []Block
	for _, r := range runs(on, 3) {
		l := Block{Top: b.Top + r[0], Bottom: b.Top + r[1], Left: b.Right, Right: b.Left}
		for y := l.Top; y < l.Bottom; y++ {
			for x := b.Left; x < b.Right; x++ {
				if ink(x, y) {
					l.Left = min(l.Left, x)
					break
				}
			}
			for x := b.Right - 1; x >= b.Left; x-- {
				if ink(x, y) {
					l.Right = max(l.Right, x+1)
					break
				}
			}
		}
		out = append(out, l)
		if len(out) >= 12 {
			break
		}
	}
	return out
}

// runs returns [start, end) ranges of true values, joining ranges separated
// by fewer than gap false values; ranges under 3 long are noise.
func runs(v []bool, gap int) [][2]int {
	var out [][2]int
	start, last := -1, -gap-1
	for i, on := range v {
		if !on {
			continue
		}
		if start >= 0 && i-last > gap {
			if last+1-start >= 3 {
				out = append(out, [2]int{start, last + 1})
			}
			start = -1
		}
		if start < 0 {
			start = i
		}
		last = i
	}
	if start >= 0 && last+1-start >= 3 {
		out = append(out, [2]int{start, last + 1})
	}
	return out
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func lineList(ls []Block) string {
	parts := make([]string, len(ls))
	for i, l := range ls {
		parts[i] = fmt.Sprintf("y %d, %d px tall, %d px wide", l.Top, l.Bottom-l.Top, l.Right-l.Left)
	}
	return strings.Join(parts, "; ")
}

// fontHint turns a text line's ink height into a font-size range: ink is
// about 0.72 of the size with capitals only, 0.95 with descenders.
func fontHint(l Block) string {
	h := l.Bottom - l.Top
	if h < 8 || h > 110 || l.Right-l.Left < 2*h {
		return "" // not a text line (a shape, a picture, a button)
	}
	return fmt.Sprintf(", text ~%d-%dpx", int(float64(h)/0.95+0.5), int(float64(h)/0.72+0.5))
}

// DescribeLayout writes rows, blocks and lines for a prompt.
func DescribeLayout(rows []Row) string {
	var w strings.Builder
	for i, r := range rows {
		fmt.Fprintf(&w, "row %d: y %d-%d (%d px tall)", i+1, r.Top, r.Bottom, r.Bottom-r.Top)
		if len(r.Columns) > 1 {
			fmt.Fprintf(&w, ", %d blocks side by side", len(r.Columns))
		}
		w.WriteString("\n")
		for j, c := range r.Columns {
			fmt.Fprintf(&w, "  block %d: x %d-%d (%d wide)", j+1, c.Left, c.Right, c.Right-c.Left)
			if len(c.Lines) > 1 {
				fmt.Fprintf(&w, ", %d lines:", len(c.Lines))
				for _, l := range c.Lines {
					fmt.Fprintf(&w, " [y %d-%d, %d tall, x %d-%d%s]", l.Top, l.Bottom, l.Bottom-l.Top, l.Left, l.Right, fontHint(l))
				}
			}
			w.WriteString("\n")
		}
	}
	return w.String()
}

// CompareLayout lists where the built section's rows, blocks and lines
// differ from the design's by more than tol px: exact notes for the builder.
func CompareLayout(want, got []Row, tol int) []string {
	var out []string
	if len(want) != len(got) {
		out = append(out, fmt.Sprintf("The design has %s of content; yours has %d.", plural(len(want), "row"), len(got)))
	}
	for i := 0; i < len(want) && i < len(got) && len(out) < 10; i++ {
		w, g := want[i], got[i]
		if abs(w.Top-g.Top) > tol || abs(w.Bottom-g.Bottom) > tol {
			out = append(out, fmt.Sprintf("Row %d is at y %d-%d (%d px tall); in the design it is at y %d-%d (%d px tall).",
				i+1, g.Top, g.Bottom, g.Bottom-g.Top, w.Top, w.Bottom, w.Bottom-w.Top))
		}
		if len(w.Columns) != len(g.Columns) {
			out = append(out, fmt.Sprintf("Row %d has %s side by side; the design has %d.", i+1, plural(len(g.Columns), "block"), len(w.Columns)))
			continue
		}
		for j := range w.Columns {
			wc, gc := w.Columns[j], g.Columns[j]
			if abs(wc.Left-gc.Left) > tol || abs(wc.Right-gc.Right) > tol {
				out = append(out, fmt.Sprintf("Row %d, block %d spans x %d-%d (%d wide); in the design x %d-%d (%d wide).",
					i+1, j+1, gc.Left, gc.Right, gc.Right-gc.Left, wc.Left, wc.Right, wc.Right-wc.Left))
			}
			if len(wc.Lines) != len(gc.Lines) {
				out = append(out, fmt.Sprintf("Row %d, block %d has %s (text wraps differently or sizes differ); the design has %d: %s.",
					i+1, j+1, plural(len(gc.Lines), "line"), len(wc.Lines), lineList(wc.Lines)))
				continue
			}
			for k := range wc.Lines {
				wl, gl := wc.Lines[k], gc.Lines[k]
				if abs((wl.Bottom-wl.Top)-(gl.Bottom-gl.Top)) > 3 || abs(wl.Top-gl.Top) > tol || abs((wl.Right-wl.Left)-(gl.Right-gl.Left)) > 2*tol {
					out = append(out, fmt.Sprintf("Row %d, block %d, line %d: yours is at y %d, %d px tall, %d wide; the design's is at y %d, %d px tall, %d wide.",
						i+1, j+1, k+1, gl.Top, gl.Bottom-gl.Top, gl.Right-gl.Left, wl.Top, wl.Bottom-wl.Top, wl.Right-wl.Left))
				}
			}
		}
	}
	if len(out) > 10 {
		out = out[:10]
	}
	return out
}
