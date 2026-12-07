package aiskill

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"hexilo/connectors/website"
	"hexilo/engine/llm"
	"hexilo/engine/skill"
)

type reqProvider struct {
	answer string
	reqs   []llm.Request
}

func (f *reqProvider) Model(llm.Role) string { return "fake-bee" }
func (f *reqProvider) Complete(_ context.Context, r llm.Request) (*llm.Response, error) {
	f.reqs = append(f.reqs, r)
	return &llm.Response{Text: f.answer, Model: "fake-bee"}, nil
}

func runBee(t *testing.T, name string, p llm.Provider, cell skill.Cell, page string, ctx context.Context) []skill.Finding {
	t.Helper()
	r := skill.NewRegistry()
	Register(r, p)
	s, ok := r.Get(name)
	if !ok || !s.Supports("page") || !s.UsesModel {
		t.Fatalf("%s not registered for pages", name)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := (&skill.Executor{}).Run(WithBudget(ctx, &fakeBudget{allow: true}), s, cell, []byte(page))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func words(n int, seed string) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(seed)
		b.WriteString(strings.Repeat("x", i%7))
		b.WriteByte(' ')
	}
	return b.String()
}

func page(title, desc, body string) string {
	return `<html><head><title>` + title + `</title><meta name="description" content="` + desc + `"></head><body>` + body + `</body></html>`
}

func pageCell(ctx map[string]any) skill.Cell {
	if ctx == nil {
		ctx = map[string]any{}
	}
	ctx["url"] = "https://shop.test/a"
	return skill.Cell{CellID: "1", Type: "page", Context: ctx}
}

func TestTitleMatch(t *testing.T) {
	p := &reqProvider{answer: `{"issues":[
		{"kind":"title_mismatch","explanation":"The page sells bread; the title is about yoga.","suggestion":"Sourdough bread & pastries","confidence":0.9},
		{"kind":"bogus","explanation":"","suggestion":"","confidence":1}]}`}
	html := page("Yoga classes", "Fresh bread daily from our bakery in town, baked every morning.", "<h1>Bakery</h1><p>"+words(80, "bread")+"</p>")
	out := runBee(t, "title-match", p, pageCell(nil), html, nil)
	if len(out) != 1 || out[0].Title != "Title does not match the page content" ||
		out[0].SuggestedFix != "<title>Sourdough bread &amp; pastries</title>" || out[0].Evidence[0] != `title: "Yoga classes"` {
		t.Fatalf("findings: %+v", out)
	}
	if len(p.reqs) != 1 || !strings.Contains(p.reqs[0].Prompt, "<page_digest>") {
		t.Fatalf("prompt: %+v", p.reqs)
	}

	// Too little text to judge: no call.
	p.reqs = nil
	if out := runBee(t, "title-match", p, pageCell(nil), page("Yoga", "", "<p>hi</p>"), nil); len(out) != 0 || len(p.reqs) != 0 {
		t.Fatalf("short page: %+v, %d calls", out, len(p.reqs))
	}
}

func TestThinContent(t *testing.T) {
	p := &reqProvider{answer: `{"issues":[
		{"kind":"thin_content","url":"","explanation":"A service page with one sentence.","suggestion":"Describe the service.","confidence":0.8},
		{"kind":"near_duplicate","url":"https://shop.test/b","explanation":"Same text.","suggestion":"Add a canonical link.","confidence":0.8},
		{"kind":"near_duplicate","url":"https://elsewhere.test/","explanation":"Made up.","suggestion":"","confidence":0.8}]}`}

	// Long page with no near-duplicates: no call.
	long := page("Bread", "", "<p>"+words(300, "loaf")+"</p>")
	if out := runBee(t, "thin-content", p, pageCell(nil), long, nil); len(out) != 0 || len(p.reqs) != 0 {
		t.Fatalf("long page: %+v", out)
	}

	// A near-duplicate whose stored signature still matches the page as it is now.
	body := "<p>" + words(300, "loaf") + "</p>"
	sig := website.Signature(website.MainWords([]byte(page("", "", body))))
	dups := toJSON(t, []website.NearDuplicate{{URL: "https://shop.test/b", Similarity: 0.95, Signature: sig}})
	out := runBee(t, "thin-content", p, pageCell(map[string]any{"near_duplicates": dups}), page("Bread", "", body), nil)
	if len(out) != 1 || out[0].Title != "Page content is nearly the same as another page" || !strings.Contains(out[0].Evidence[0], "https://shop.test/b") {
		t.Fatalf("near duplicate: %+v", out)
	}

	// After a rewrite the old signature no longer matches: no call.
	p.reqs = nil
	rewritten := page("Bread", "", "<p>"+words(300, "rye")+"</p>")
	if out := runBee(t, "thin-content", p, pageCell(map[string]any{"near_duplicates": dups}), rewritten, nil); len(out) != 0 || len(p.reqs) != 0 {
		t.Fatalf("rewritten: %+v", out)
	}

	// An index page that is mostly links is short by design: no call.
	p.reqs = nil
	hub := page("Guides", "", `<ul><li><a href="/a">Tomatoes</a>: growing them.</li><li><a href="/b">Roses</a>: pruning.</li><li><a href="/c">Lawns</a>: mowing.</li></ul>`)
	if out := runBee(t, "thin-content", p, pageCell(nil), hub, nil); len(out) != 0 || len(p.reqs) != 0 {
		t.Fatalf("hub page: %+v", out)
	}

	// A thin page.
	out = runBee(t, "thin-content", p, pageCell(nil), page("Plumbing", "", "<p>We fix pipes.</p>"), nil)
	if len(out) != 1 || out[0].Title != "Page has thin content" || out[0].Evidence[0] != "3 words of main text" {
		t.Fatalf("thin: %+v", out)
	}
}

func toJSON(t *testing.T, v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestAltText(t *testing.T) {
	html := page("Bakery", "", `<p>Our shop.</p>
		<img src="/img/IMG_2041.jpg" alt="IMG_2041">
		<img src="/img/loaf.jpg">
		<img src="/img/rule.png" alt="">
		<img src="/img/team.jpg" alt="Our bakers at the oven">
		<img src="/img/icon.png" role="presentation">
		<img src="/img/shop.jpg" alt="image">`)
	p := &reqProvider{answer: `{"images":[
		{"index":1,"decorative":false,"alt":"Sourdough loaves on a rack","current_ok":false,"confidence":0.9},
		{"index":2,"decorative":false,"alt":"A sliced \"rye\" loaf","current_ok":false,"confidence":0.8},
		{"index":3,"decorative":false,"alt":"The shop front","current_ok":true,"confidence":0.7},
		{"index":9,"decorative":false,"alt":"nope","current_ok":false,"confidence":1}]}`}

	// Without a way to fetch images the bee does nothing.
	if out := runBee(t, "alt-text", p, pageCell(nil), html, nil); len(out) != 0 || len(p.reqs) != 0 {
		t.Fatalf("no fetcher: %+v", out)
	}

	var fetched []string
	ctx := WithImageFetcher(context.Background(), func(_ context.Context, u string) ([]byte, string, error) {
		fetched = append(fetched, u)
		return []byte("img"), "image/jpeg", nil
	})
	out := runBee(t, "alt-text", p, pageCell(nil), html, ctx)
	want := []string{"https://shop.test/img/IMG_2041.jpg", "https://shop.test/img/loaf.jpg", "https://shop.test/img/shop.jpg"}
	if strings.Join(fetched, " ") != strings.Join(want, " ") {
		t.Fatalf("fetched %v", fetched)
	}
	if len(p.reqs) != 1 || len(p.reqs[0].Images) != 3 || !strings.Contains(p.reqs[0].Images[1].Label, "(no alt attribute)") {
		t.Fatalf("request: %+v", p.reqs)
	}
	if len(out) != 2 {
		t.Fatalf("findings: %+v", out)
	}
	if out[0].Title != "1 image(s) have alt text that does not describe the image" ||
		out[0].Evidence[0] != `<img src="https://shop.test/img/IMG_2041.jpg" alt="Sourdough loaves on a rack"> (now "IMG_2041")` {
		t.Fatalf("junk alt: %+v", out[0])
	}
	if out[1].Title != "Suggested alt text for 1 image(s) without it" || out[1].Severity != "info" ||
		!strings.Contains(out[1].SuggestedFix, `alt="A sliced &#34;rye&#34; loaf"`) {
		t.Fatalf("missing alt: %+v", out[1])
	}
}

func TestRewrites(t *testing.T) {
	p := &reqProvider{answer: `{"title":"Sourdough bread | Bakery","description":"","h1":"Fresh sourdough bread"}`}
	body := "<h1>A</h1><h1>B</h1><p>" + words(40, "bread") + "</p>"
	ok := page("Sourdough bread | Bakery", "Fresh sourdough and pastries baked every morning in our small bakery.", "<h1>Bread</h1><p>"+words(40, "bread")+"</p>")
	if out := runBee(t, "rewrites", p, pageCell(nil), ok, nil); len(out) != 0 || len(p.reqs) != 0 {
		t.Fatalf("fine page: %+v", out)
	}
	out := runBee(t, "rewrites", p, pageCell(map[string]any{"same_title": []any{"https://shop.test/b"}}),
		page("Home", "Fresh sourdough and pastries baked every morning in our small bakery.", body), nil)
	if len(out) != 1 || out[0].SuggestedFix != "<title>Sourdough bread | Bakery</title>\n<h1>Fresh sourdough bread</h1>" ||
		!strings.Contains(strings.Join(out[0].Evidence, "\n"), "h1: 2 of them") {
		t.Fatalf("rewrite: %+v", out)
	}
	if !strings.Contains(p.reqs[0].Prompt, "title: 4 characters") {
		t.Fatalf("prompt: %s", p.reqs[0].Prompt)
	}
}
