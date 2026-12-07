package website

import (
	"bytes"
	"fmt"
	"strings"

	"golang.org/x/net/html"
)

// Digest returns a compact, readable view of a page for the queen: the head
// tags that matter for SEO and mobile, the heading outline, and a visible-text
// excerpt. Raw HTML is mostly scripts and markup; this keeps queen calls
// small without hiding anything the website skills report on.
func Digest(page []byte, maxText int) string {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return string(page)
	}
	var head, outline []string
	var text strings.Builder
	images, imagesNoAlt := 0, 0

	var walk func(n *html.Node, inBody bool)
	walk = func(n *html.Node, inBody bool) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "script", "style", "noscript", "template", "svg":
				return
			case "html":
				head = append(head, fmt.Sprintf(`<html lang=%q>`, attr(n, "lang")))
			case "title":
				head = append(head, "<title>"+nodeText(n)+"</title>")
			case "meta":
				// Written as real markup: the queen once read "<meta robots ...>"
				// as an invalid tag and rejected a real noindex finding.
				key, name := "name", attr(n, "name")
				if name == "" {
					key, name = "property", attr(n, "property")
				}
				if name == "" {
					key, name = "http-equiv", attr(n, "http-equiv")
				}
				if name != "" {
					head = append(head, fmt.Sprintf(`<meta %s=%q content=%q>`, key, name, attr(n, "content")))
				} else if cs := attr(n, "charset"); cs != "" {
					head = append(head, fmt.Sprintf(`<meta charset=%q>`, cs))
				}
			case "link":
				if rel := attr(n, "rel"); rel == "canonical" || rel == "alternate" {
					head = append(head, fmt.Sprintf(`<link rel=%q href=%q>`, rel, attr(n, "href")))
				}
			case "body":
				inBody = true
			case "h1", "h2", "h3", "h4", "h5", "h6":
				// Every level: a skipped level (h2 then h4) must be visible here.
				t := nodeText(n)
				if t == "" {
					t = "(empty)"
				}
				outline = append(outline, fmt.Sprintf("%s: %s", n.Data, t))
			case "img":
				images++
				if _, ok := attrOK(n, "alt"); !ok {
					imagesNoAlt++
				}
			}
		}
		if n.Type == html.TextNode && inBody {
			if t := strings.Join(strings.Fields(n.Data), " "); t != "" && text.Len() < maxText {
				text.WriteString(t)
				text.WriteString(" ")
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch, inBody)
		}
	}
	walk(doc, false)

	visible := strings.TrimSpace(text.String())
	cut := ""
	if len(visible) > maxText {
		visible, cut = visible[:maxText], " [text cut]"
	}
	var b strings.Builder
	b.WriteString("HEAD:\n")
	for _, h := range head {
		b.WriteString("  " + h + "\n")
	}
	b.WriteString("HEADINGS:\n")
	if len(outline) == 0 {
		b.WriteString("  (none)\n")
	}
	for _, o := range outline {
		b.WriteString("  " + o + "\n")
	}
	fmt.Fprintf(&b, "IMAGES: %d (%d without alt attribute)\n", images, imagesNoAlt)
	fmt.Fprintf(&b, "VISIBLE TEXT%s:\n  %s\n", cut, visible)
	return b.String()
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

func attrOK(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val, true
		}
	}
	return "", false
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
