package mission

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeSkills map[string][]string // name -> cell types (nil = any)

func (f fakeSkills) SkillSupports(name, cellType string) (bool, bool) {
	types, ok := f[name]
	if !ok {
		return false, false
	}
	if types == nil {
		return true, true
	}
	for _, t := range types {
		if t == cellType {
			return true, true
		}
	}
	return true, false
}

var skills = fakeSkills{"double-words": {"text"}, "lighthouse": {"page"}}

const valid = `
mission: demo
source:
  type: list
  cells:
    - key: a
      content: "hello"
      context: { traffic: 10 }
    - content: "world"
cell: text
priority: traffic
skills: [double-words]
`

func TestParseValidAndDefaults(t *testing.T) {
	m, err := Parse([]byte(valid), skills)
	if err != nil {
		t.Fatal(err)
	}
	if m.Bees != DefaultBees || m.Verify.Mode != "queen" || m.Verify.Threshold() != DefaultMinConfidence {
		t.Fatalf("defaults not applied: %+v", m)
	}
	if m.Source.Cells[1].Key != "cell-2" {
		t.Fatalf("default key: %q", m.Source.Cells[1].Key)
	}
	if m.Demand(m.Source.Cells[0]) != 10 || m.Demand(m.Source.Cells[1]) != 0 {
		t.Fatal("demand wrong")
	}
	if m.Checksum == "" {
		t.Fatal("no checksum")
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]struct{ yaml, want string }{
		"missing skills":  {strings.Replace(valid, "skills: [double-words]", "", 1), "skills"},
		"unknown field":   {valid + "colour: blue\n", "colour"},
		"bad name":        {strings.Replace(valid, "mission: demo", "mission: Demo Mission", 1), "/mission"},
		"unknown skill":   {strings.Replace(valid, "[double-words]", "[nope]", 1), `unknown skill "nope"`},
		"wrong cell type": {strings.Replace(valid, "[double-words]", "[lighthouse]", 1), "does not accept"},
		"bad source type": {strings.Replace(valid, "type: list", "type: ftp", 1), "/source"},
		"priority string": {strings.Replace(valid, "traffic: 10", `traffic: "high"`, 1), "must be a number"},
		"duplicate key":   {strings.Replace(valid, "- content: \"world\"", "- key: a\n      content: x", 1), "duplicate cell key"},
		"bad bees":        {valid + "bees: 0\n", "/bees"},
		"bad confidence":  {valid + "verify: { min_confidence: 2 }\n", "/verify/min_confidence"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml), skills)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want error containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestLoadDir(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(valid), 0o644)
	os.WriteFile(filepath.Join(dir, "b.yml"), []byte(valid), 0o644) // duplicate name
	os.WriteFile(filepath.Join(dir, "c.yaml"), []byte("mission: [oops"), 0o644)
	got, err := LoadDir(dir, skills)
	if len(got) != 1 || got["demo"] == nil {
		t.Fatalf("got %v", got)
	}
	if err == nil || !strings.Contains(err.Error(), "already defined") || !strings.Contains(err.Error(), "c.yaml") {
		t.Fatalf("want duplicate + yaml errors, got %v", err)
	}
}

// The repo's own missions must always load.
func TestRepoMissionsLoad(t *testing.T) {
	got, err := LoadDir(filepath.Join("..", "..", "missions"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("no missions in repo")
	}
}

const website = `
mission: site
source:
  type: website
  max_pages: 20
cell: page
skills: [lighthouse]
`

func TestWebsiteSourceAndWithURL(t *testing.T) {
	m, err := Parse([]byte(website), skills)
	if err != nil {
		t.Fatal(err)
	}
	if m.Source.MaxPages != 20 || m.Source.URL != "" {
		t.Fatalf("source: %+v", m.Source)
	}
	c, err := m.WithURL("https://Example.com/start")
	if err != nil || c.Source.URL != "https://Example.com/start" || m.Source.URL != "" {
		t.Fatalf("WithURL: %v %+v (original %q)", err, c.Source, m.Source.URL)
	}
	for _, bad := range []string{"ftp://x", "/relative", "https://user:pw@site.com", "not a url"} {
		if _, err := m.WithURL(bad); err == nil {
			t.Errorf("WithURL(%q) accepted", bad)
		}
	}
	if _, err := Parse([]byte(strings.Replace(website, "max_pages: 20", "max_pages: 0", 1)), skills); err == nil {
		t.Fatal("max_pages 0 accepted")
	}
	if _, err := Parse([]byte(strings.Replace(website, "max_pages: 20", "url: javascript:alert(1)", 1)), skills); err == nil {
		t.Fatal("non-http url accepted")
	}
	list, _ := Parse([]byte(valid), skills)
	if _, err := list.WithURL("https://x.com"); err == nil {
		t.Fatal("WithURL on list mission accepted")
	}
}

func TestRepoSourceAndWithRepo(t *testing.T) {
	src := "mission: code\nsource:\n  type: repo\n  path: vulnerable-api\n  test: npm test\ncell: text\nskills: [double-words]\n"
	m, err := Parse([]byte(src), skills)
	if err != nil {
		t.Fatal(err)
	}
	if m.Source.Path != "vulnerable-api" || m.Source.Test != "npm test" || m.Source.TestImage != DefaultTestImage {
		t.Fatalf("source: %+v", m.Source)
	}
	c, err := m.WithRepo(" other ")
	if err != nil || c.Source.Path != "other" || m.Source.Path != "vulnerable-api" {
		t.Fatalf("WithRepo: %+v %v", c, err)
	}
	if _, err := Parse([]byte(strings.Replace(src, "test: npm test", "url: https://x", 1)), skills); err == nil {
		t.Fatal("website field accepted on a repo source")
	}
	if _, err := Parse([]byte(strings.Replace(src, "test: npm test", "test_image: \"bad image; rm\"", 1)), skills); err == nil {
		t.Fatal("bad image accepted")
	}
}
