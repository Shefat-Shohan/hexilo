package swarm

import (
	"context"
	"image"
	"os"
	"path/filepath"
	"testing"

	"hexilo/engine/design"
	"hexilo/engine/skill"
	"hexilo/engine/storage"
)

// The font check finds the fonts the sample designs were made with.
func TestPickFontsSamples(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1")
	}
	files, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{Files: files, Shooter: &Shooter{Docker: &skill.DockerRunner{}, Image: "swarm-skill-browser:dev",
		BuildDir: filepath.Join("..", "..", "skills", "browser")}}
	cases := []struct {
		name, head, body string
		heads            []Section
	}{
		{"coffee", "DejaVu Serif", "DejaVu Sans", []Section{
			{Kind: "nav", Top: 0, Bottom: 94, Text: []string{"Ember & Bean"}},
			{Kind: "hero", Top: 94, Bottom: 632, Text: []string{"Small-batch coffee, roasted every morning.", "Single-origin beans from farms we visit ourselves, roasted in our shop on Lake Road and poured by people who love it."}},
		}},
		{"portfolio", "DejaVu Sans", "DejaVu Sans", []Section{
			{Kind: "nav", Top: 0, Bottom: 102, Text: []string{"Nadia Rahman"}},
			{Kind: "hero", Top: 102, Bottom: 469, Text: []string{"I design calm, useful products for busy people.", "Product designer in Dhaka. Eight years of apps for banks, clinics and schools, from first sketch to launch."}},
		}},
	}
	for _, c := range cases {
		b, err := os.ReadFile("../../samples/designs/" + c.name + ".png")
		if err != nil {
			t.Fatal(err)
		}
		src, _ := design.Decode(b)
		d := &Design{Width: 1280, Height: src.Bounds().Dy(), Sections: c.heads, Tokens: Tokens{FontHeading: "Noto Sans", FontBody: "Noto Sans"}}
		for i := range d.Sections {
			s := &d.Sections[i]
			s.Measure = design.MeasureSection(design.Crop(src, image.Rect(0, s.Top, 1280, s.Bottom)))
		}
		if err := e.pickFonts(context.Background(), d, src); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if d.Tokens.FontHeading != c.head || d.Tokens.FontBody != c.body {
			t.Errorf("%s: picked %s %d / %s; want %s / %s", c.name, d.Tokens.FontHeading, d.Tokens.HeadingWeight, d.Tokens.FontBody, c.head, c.body)
		}
	}
}
