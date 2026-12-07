package design

import (
	"strings"
	"testing"
)

func TestFixContrast(t *testing.T) {
	if r := Contrast("#ffffff", "#000000"); r < 20.9 || r > 21.1 {
		t.Fatalf("white on black %v", r)
	}
	// Dark text on a dark background gets lighter; on red it gets darker.
	fix, ok := FixContrast("#50586e", "#0e1630", 4.5)
	if !ok || Contrast(fix, "#0e1630") < 4.5 || fix <= "#50586e" {
		t.Fatalf("fix %s", fix)
	}
	fix, ok = FixContrast("#ffffff", "#5b8cff", 4.5)
	if !ok || Contrast(fix, "#5b8cff") < 4.5 {
		t.Fatalf("white on blue: %s", fix)
	}
	h := ContrastHint("Element has insufficient color contrast of 4.37 (foreground color: #3a0000, background color: #e0483e, font size: 12.0pt (16px), font weight: normal). Expected contrast ratio of 4.5:1")
	if !strings.HasPrefix(h, "use #") || !strings.Contains(h, "instead of #3a0000") {
		t.Fatalf("hint %q", h)
	}
}
