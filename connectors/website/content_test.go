package website

import (
	"strings"
	"testing"
)

func TestMainWordsSkipsChrome(t *testing.T) {
	page := []byte(`<html><head><title>T</title></head><body><nav>Home About</nav><header>Logo</header>
		<main><h1>Bread, rye &amp; more!</h1><p>পাউরুটি ভালো</p></main><footer>Address</footer><script>x()</script></body></html>`)
	got := strings.Join(MainWords(page), " ")
	if got != "bread rye more পাউরুটি ভালো" {
		t.Fatalf("got %q", got)
	}
}

func TestNearDuplicates(t *testing.T) {
	base := strings.Repeat("our yoga class builds strength and calm with slow flowing movement for every level ", 6)
	same := "<html><body><main><p>" + base + "</p></main></body></html>"
	tweak := "<html><body><main><p>" + base + " bring water</p></main></body></html>"
	other := "<html><body><main><p>" + strings.Repeat("spin class means loud music hills sprints and a sweaty towel every lunchtime ", 6) + "</p></main></body></html>"
	short := "<html><body><main><p>Call us.</p></main></body></html>"
	pages := []*Page{{URL: "a", HTML: []byte(same)}, {URL: "b", HTML: []byte(tweak)}, {URL: "c", HTML: []byte(other)}, {URL: "d", HTML: []byte(short)}}
	markContent(pages)
	if len(pages[0].NearDuplicates) != 1 || pages[0].NearDuplicates[0].URL != "b" || pages[0].NearDuplicates[0].Similarity < 0.8 {
		t.Fatalf("a: %+v", pages[0].NearDuplicates)
	}
	if len(pages[2].NearDuplicates) != 0 || len(pages[3].NearDuplicates) != 0 {
		t.Fatalf("c or d marked: %+v %+v", pages[2].NearDuplicates, pages[3].NearDuplicates)
	}
	if pages[3].WordCount != 2 {
		t.Fatalf("word count: %d", pages[3].WordCount)
	}
	// The stored signature lets a re-check compare again.
	if s := Similarity(Signature(MainWords([]byte(same))), pages[1].NearDuplicates[0].Signature); s != 1 {
		t.Fatalf("re-check similarity: %v", s)
	}
}
