package design

import (
	"os"
	"testing"
)

func TestRuler(t *testing.T) {
	b, err := os.ReadFile("../../samples/designs/portfolio.png")
	if err != nil {
		t.Skip("sample missing")
	}
	img, _ := Decode(b)
	r := Ruler(img, 100)
	if r.Bounds() != img.Bounds() || r.RGBAAt(0, 100) == img.RGBAAt(0, 100) {
		t.Fatal("no guide line at y 100")
	}
	if out := os.Getenv("RULER_OUT"); out != "" {
		_ = os.WriteFile(out, JPEG(Fit(r, 1600), 85), 0o644)
	}
}
