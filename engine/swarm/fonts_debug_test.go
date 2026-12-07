package swarm

import (
	"image"
	"os"
	"testing"

	"hexilo/engine/design"
)

func TestTextBlocksDebug(t *testing.T) {
	b, _ := os.ReadFile("../../samples/designs/portfolio.png")
	src, _ := design.Decode(b)
	d := &Design{Width: 1280, Sections: []Section{{Kind: "hero", Top: 102, Bottom: 469, Text: []string{"I design calm, useful products for busy people.", "Product designer in Dhaka."}}}}
	s := &d.Sections[0]
	s.Measure = design.MeasureSection(design.Crop(src, image.Rect(0, s.Top, 1280, s.Bottom)))
	t.Log(design.DescribeLayout(design.Layout(design.Crop(src, image.Rect(0, s.Top, 1280, s.Bottom)), s.Measure.Background)))
	h, bd := textBlocks(d, src)
	t.Logf("head %+v", h != nil)
	if bd != nil {
		t.Logf("body h=%d lines=%d w=%d pitch=%.1f lines=%v", bd.h, bd.lines, bd.width, bd.pitch, inkLines(bd.ink))
	} else {
		t.Log("no body")
	}
}
