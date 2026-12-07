package website

import (
	"bytes"
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/html"
)

// Content facts for the AI bees: how much a page says, and which pages say
// nearly the same thing. Navigation, headers, footers and sidebars repeat on
// every page, so they are left out of both.

// NearDuplicate is another crawled page whose main text is nearly the same.
type NearDuplicate struct {
	URL        string   `json:"url"`
	Similarity float64  `json:"similarity"` // estimated share of 5-word phrases in common (0-1)
	Signature  []uint32 `json:"signature"`  // the other page's MinHash, so a re-check can compare again
}

const (
	shingleWords   = 5
	signatureSize  = 64
	nearDuplicate  = 0.8 // similarity from which two pages count as near-duplicates
	minWordsToJoin = 30  // shorter pages are judged as thin, not as duplicates
	maxCompare     = 500 // pages compared pairwise
)

// MainWords returns the words of the page's main text, lower-cased, without
// punctuation and without nav, header, footer, aside, scripts and styles.
func MainWords(page []byte) []string {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil
	}
	var b strings.Builder
	var walk func(n *html.Node, inBody bool)
	walk = func(n *html.Node, inBody bool) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "template", "svg", "nav", "header", "footer", "aside", "head":
				return
			case "body":
				inBody = true
			}
		}
		if n.Type == html.TextNode && inBody {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch, inBody)
		}
	}
	walk(doc, false)
	return strings.FieldsFunc(strings.ToLower(b.String()), func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r))
	})
}

// Signature is a MinHash of the page's 5-word phrases; nil for pages too
// short to have one.
func Signature(words []string) []uint32 {
	if len(words) < shingleWords {
		return nil
	}
	sig := make([]uint32, signatureSize)
	for i := range sig {
		sig[i] = math.MaxUint32
	}
	for i := 0; i+shingleWords <= len(words); i++ {
		h := fnv.New64a()
		h.Write([]byte(strings.Join(words[i:i+shingleWords], " ")))
		x := h.Sum64()
		for k := range sig {
			// One hash per slot: splitmix64 of the shingle hash and the slot number.
			z := x + uint64(k+1)*0x9E3779B97F4A7C15
			z = (z ^ z>>30) * 0xBF58476D1CE4E5B9
			z = (z ^ z>>27) * 0x94D049BB133111EB
			v := uint32((z ^ z>>31) >> 32)
			if v < sig[k] {
				sig[k] = v
			}
		}
	}
	return sig
}

// Similarity estimates the share of phrases two signatures have in common.
func Similarity(a, b []uint32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	same := 0
	for i := range a {
		if a[i] == b[i] {
			same++
		}
	}
	return float64(same) / float64(len(a))
}

// markContent sets WordCount, signature and NearDuplicates on each page.
func markContent(pages []*Page) {
	sigs := make([][]uint32, len(pages))
	for i, p := range pages {
		words := MainWords(p.HTML)
		p.WordCount = len(words)
		if p.WordCount >= minWordsToJoin {
			sigs[i] = Signature(words)
		}
	}
	n := min(len(pages), maxCompare)
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if sigs[i] == nil || sigs[j] == nil {
				continue
			}
			if s := Similarity(sigs[i], sigs[j]); s >= nearDuplicate {
				s = math.Round(s*100) / 100
				pages[i].NearDuplicates = append(pages[i].NearDuplicates, NearDuplicate{URL: pages[j].URL, Similarity: s, Signature: sigs[j]})
				pages[j].NearDuplicates = append(pages[j].NearDuplicates, NearDuplicate{URL: pages[i].URL, Similarity: s, Signature: sigs[i]})
			}
		}
	}
}

// FetchImage downloads one image for the alt-text bee: a single GET under
// the same address guard as the crawl, at most maxBytes, image types only.
func FetchImage(ctx context.Context, rawURL string, allowPrivate bool, maxBytes int64) ([]byte, string, error) {
	client := newHTTPClient(20*time.Second, allowPrivate)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/*;q=0.8")
	// Follow a few redirects by hand: the client never follows them itself.
	for hop := 0; hop < 4; hop++ {
		res, err := client.Do(req)
		if err != nil {
			return nil, "", err
		}
		if loc := res.Header.Get("Location"); res.StatusCode >= 300 && res.StatusCode < 400 && loc != "" {
			res.Body.Close()
			next, err := req.URL.Parse(loc)
			if err != nil {
				return nil, "", err
			}
			if req, err = http.NewRequestWithContext(ctx, http.MethodGet, next.String(), nil); err != nil {
				return nil, "", err
			}
			req.Header.Set("User-Agent", UserAgent)
			continue
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return nil, "", fmt.Errorf("HTTP %d", res.StatusCode)
		}
		mt, _, _ := mime.ParseMediaType(res.Header.Get("Content-Type"))
		if !strings.HasPrefix(mt, "image/") {
			return nil, "", fmt.Errorf("not an image (%s)", mt)
		}
		body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
		if err != nil {
			return nil, "", err
		}
		if int64(len(body)) > maxBytes {
			return nil, "", fmt.Errorf("image over %d bytes", maxBytes)
		}
		return body, mt, nil
	}
	return nil, "", fmt.Errorf("too many redirects")
}
