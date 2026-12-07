package design

import (
	"strings"
	"testing"
)

func TestCleanHTML(t *testing.T) {
	in := `<section class="hero" onclick="x()"><h1>Hi</h1><script>alert(1)</script>
<img src="assets/cup.png" alt="cup"><img src="https://evil.example/a.png" alt="x">
<a href="javascript:alert(1)">bad</a><a href="#menu">menu</a><!-- note -->
<form action="https://evil.example"><button>Go</button></form><iframe src="x"></iframe>
<div style="background:url(https://evil.example/t.png); color: red">t</div></section>`
	out, notes := CleanHTML(in)
	for _, bad := range []string{"script", "onclick", "evil.example", "javascript:", "iframe", "<!--", "action="} {
		if strings.Contains(out, bad) {
			t.Fatalf("kept %q:\n%s", bad, out)
		}
	}
	for _, good := range []string{`<h1>Hi</h1>`, `src="assets/cup.png"`, `href="#menu"`, `<button>Go</button>`, "color: red"} {
		if !strings.Contains(out, good) {
			t.Fatalf("lost %q:\n%s", good, out)
		}
	}
	if len(notes) < 3 {
		t.Fatalf("notes: %v", notes)
	}
}

func TestScopeCSS(t *testing.T) {
	css := `@import url("https://fonts.example/x.css");
:root { --x: 1px; }
body, .hero { background: url('https://evil.example/bg.png'), url(assets/bg.png); }
h1 { color: red; } </style><script>`
	out := ScopeCSS(css, 7)
	if !strings.HasPrefix(out, `[data-section="7"] {`) || strings.Contains(out, "@import") || strings.Contains(out, "evil") ||
		!strings.Contains(out, "url(assets/bg.png)") || strings.Contains(out, "</style") || !strings.Contains(out, "& {") || !strings.Contains(out, "&, .hero") {
		t.Fatalf("scoped:\n%s", out)
	}
}
