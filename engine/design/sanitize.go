package design

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// What a builder bee writes is model output: it is cleaned before it goes
// into the page. A section may use plain HTML and CSS, its own assets
// (assets/<name>.png) and links; no scripts, frames, forms that post
// anywhere, or files from other sites.

// Limits for one section.
const (
	MaxSectionHTML = 60 << 10
	MaxSectionCSS  = 40 << 10
)

var dropped = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Iframe: true, atom.Frame: true, atom.Frameset: true, atom.Object: true,
	atom.Embed: true, atom.Link: true, atom.Meta: true, atom.Base: true, atom.Html: true, atom.Head: true,
	atom.Body: true, atom.Title: true, atom.Template: true, atom.Applet: true, atom.Noscript: true,
}

// CleanHTML returns a section's HTML with anything unsafe removed, and notes
// on what was removed (fed back to the bee next round).
func CleanHTML(fragment string) (string, []string) {
	if len(fragment) > MaxSectionHTML {
		fragment = fragment[:MaxSectionHTML]
	}
	ctx := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), ctx)
	if err != nil {
		return "", []string{"the HTML could not be read"}
	}
	var notes []string
	note := func(format string, a ...any) {
		n := fmt.Sprintf(format, a...)
		for _, x := range notes {
			if x == n {
				return
			}
		}
		notes = append(notes, n)
	}
	var clean func(n *html.Node)
	clean = func(n *html.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			switch {
			case c.Type == html.CommentNode:
				n.RemoveChild(c)
			case c.Type == html.ElementNode && dropped[c.DataAtom]:
				note("<%s> is not allowed in a section", c.Data)
				n.RemoveChild(c)
			case c.Type == html.ElementNode:
				if cleanAttrs(c, note) {
					clean(c)
				} else {
					n.RemoveChild(c)
				}
			}
			c = next
		}
	}
	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	clean(root)
	var buf bytes.Buffer
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&buf, c)
	}
	return buf.String(), notes
}

// cleanAttrs strips unsafe attributes; it returns false when the element
// should go (an image from another site).
func cleanAttrs(n *html.Node, note func(string, ...any)) bool {
	out := n.Attr[:0]
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		val := strings.TrimSpace(a.Val)
		switch {
		case strings.HasPrefix(key, "on"):
			note("event handlers (%s) are not allowed", key)
			continue
		case key == "src" || key == "srcset" || key == "poster" || key == "data":
			if !localAsset(val) {
				if n.DataAtom == atom.Img || n.DataAtom == atom.Source || n.DataAtom == atom.Video || n.DataAtom == atom.Audio {
					note("images must be one of the listed assets (assets/<name>.png); draw the rest with CSS")
					return false
				}
				continue
			}
		case key == "href" || key == "action" || key == "formaction" || key == "xlink:href":
			l := strings.ToLower(val)
			if strings.HasPrefix(l, "javascript:") || strings.HasPrefix(l, "data:") || strings.HasPrefix(l, "vbscript:") {
				note("%s must be a normal link", key)
				continue
			}
			if key != "href" {
				continue // forms do not post anywhere
			}
		case key == "style":
			a.Val = CleanCSS(a.Val)
		case key == "srcdoc":
			continue
		}
		out = append(out, a)
	}
	n.Attr = out
	return true
}

func localAsset(v string) bool {
	return strings.HasPrefix(v, "assets/") && !strings.Contains(v, "..") && !strings.ContainsAny(v, " \"'<>\\")
}

var (
	importRe = regexp.MustCompile(`(?i)@import[^;]*;?`)
	urlRe    = regexp.MustCompile(`(?i)url\(\s*(['"]?)([^'")]*)['"]?\s*\)`)
	exprRe   = regexp.MustCompile(`(?i)expression\s*\(|-moz-binding|behavior\s*:`)
)

// CleanCSS removes imports and any url() that is not one of the page's assets.
func CleanCSS(css string) string {
	if len(css) > MaxSectionCSS {
		css = css[:MaxSectionCSS]
	}
	css = strings.ReplaceAll(css, "</", "<\\/")
	css = importRe.ReplaceAllString(css, "")
	css = exprRe.ReplaceAllString(css, "")
	return urlRe.ReplaceAllStringFunc(css, func(m string) string {
		if sub := urlRe.FindStringSubmatch(m); sub != nil && localAsset(sub[2]) {
			return "url(" + sub[2] + ")"
		}
		return "none"
	})
}

// ScopeCSS nests a section's CSS under its wrapper, so one section's rules
// never style another section. Rules aimed at the whole page (:root, html,
// body) are scoped to the section too.
func ScopeCSS(css string, id int64) string {
	css = CleanCSS(css)
	css = regexp.MustCompile(`(?m)(^|[,{}\s])(:root|html|body)(\s*[,{])`).ReplaceAllString(css, "$1&$3")
	return fmt.Sprintf("[data-section=\"%d\"] {\n%s\n}\n", id, css)
}
