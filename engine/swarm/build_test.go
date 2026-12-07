package swarm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hexilo/engine/design"
)

func TestNormalizeDesign(t *testing.T) {
	d := &Design{Width: 1280, Height: 1600, Language: "", Title: strings.Repeat("t", 100),
		Tokens: Tokens{Colors: []NamedValue{{"Primary", "#c0392b"}, {"bad", "url(x);}"}, {"primary", "#000"}}, FontHeading: "Comic Sans", FontBody: "noto serif", BaseFontPx: 4, MaxWidthPx: 10},
		Sections: []Section{
			{Name: "Hero", Top: 210, Bottom: 600, Assets: []Asset{{Name: "Cup Photo", Left: 700, Top: 300, Right: 1100, Bottom: 560}, {Name: "tiny", Left: 0, Top: 300, Right: 5, Bottom: 305}}},
			{Name: "Nav", Top: 5, Bottom: 100},
			{Name: "", Top: 650, Bottom: 1500},
			{Name: "empty", Top: 900, Bottom: 900},
		}}
	// The queen saw a 640 px wide copy: positions are doubled.
	d.Sections[0].Top, d.Sections[0].Bottom = 105, 300
	d.Sections[0].Assets[0] = Asset{Name: "Cup Photo", Left: 350, Top: 150, Right: 550, Bottom: 280}
	d.Sections[1].Top, d.Sections[1].Bottom = 2, 50
	d.Sections[2].Top, d.Sections[2].Bottom = 325, 750
	normalizeDesign(d, 2)
	if len(d.Sections) != 3 {
		t.Fatalf("sections: %+v", d.Sections)
	}
	s := d.Sections
	if s[0].Name != "Nav" || s[0].Top != 0 || s[0].Bottom != s[1].Top || s[1].Bottom != s[2].Top || s[2].Bottom != 1600 || s[2].Name != "section 3" {
		t.Fatalf("not contiguous: %+v", s)
	}
	if s[1].Top != 210 || len(s[1].Assets) != 1 || s[1].Assets[0].Name != "cup-photo" || s[1].Assets[0].Left != 700 {
		t.Fatalf("hero: %+v", s[1])
	}
	tk := d.Tokens
	if len(tk.Colors) != 1 || tk.Colors[0].Name != "primary" || tk.FontHeading != "DejaVu Sans" || tk.FontBody != "Noto Serif" || tk.BaseFontPx != 12 || tk.MaxWidthPx != 1120 {
		t.Fatalf("tokens: %+v", tk)
	}
	if d.Language != "en" || len([]rune(d.Title)) != 70 {
		t.Fatalf("lang %q title %d", d.Language, len(d.Title))
	}
	css := tokensCSS(tk)
	if !strings.Contains(css, "--color-primary: #c0392b;") || !strings.Contains(css, `--font-body: "Noto Serif", serif;`) {
		t.Fatalf("css:\n%s", css)
	}
}

func TestResolveFile(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "designs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "designs", "a.png"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveFile([]string{root}, "designs/a.png"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"../a.png", "/etc/passwd", "designs/../../x", "designs/missing.png", "designs"} {
		if _, err := resolveFile([]string{root}, bad); err == nil {
			t.Fatalf("%q resolved", bad)
		}
	}
}

// The queen's section edges and picture boxes snap to what the pixels say.
func TestMeasureDesignCoffee(t *testing.T) {
	b, err := os.ReadFile("../../samples/designs/coffee.png")
	if err != nil {
		t.Skip("sample design missing")
	}
	src, err := design.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	d := &Design{Width: 1280, Height: 1572, Sections: []Section{
		{Name: "nav", Top: 0, Bottom: 96},
		{Name: "hero", Top: 96, Bottom: 540, Assets: []Asset{{Name: "cup", Left: 760, Top: 122, Right: 1180, Bottom: 542}}},
		{Name: "cards", Top: 540, Bottom: 1572},
	}}
	measureDesign(d, src)
	if d.Sections[2].Top < 625 || d.Sections[2].Top > 640 {
		t.Fatalf("band edge %d", d.Sections[2].Top)
	}
	a := d.Sections[1].Assets[0]
	if a.Left != 668 || a.Right != 1200 || a.Bottom-a.Top != 420 {
		t.Fatalf("asset %+v", a)
	}
}
