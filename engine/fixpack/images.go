package fixpack

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"net/url"
	pathpkg "path"
	"sort"
	"strconv"
	"strings"

	_ "golang.org/x/image/webp"
	_ "image/gif" // decoders

	xdraw "golang.org/x/image/draw"
	"golang.org/x/net/html"
)

const (
	maxOptimise  = 5    // images per pack
	maxImageEdge = 2000 // px; larger images are scaled down (twice the shown size when the page says it)
	jpegQuality  = 80
	webpQuality  = 78
)

// pageImages queues the page's images of at least minBytes, biggest first.
func (b *builder) pageImages(minBytes int) {
	type img struct {
		url   string
		bytes int
	}
	var list []img
	for _, r := range anyList(b.in.Context["images"]) {
		m, _ := r.(map[string]any)
		if n := num(m["bytes"]); n >= minBytes && num(m["status"]) < 400 {
			list = append(list, img{str(m["url"]), n})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].bytes > list[j].bytes })
	for _, l := range list {
		b.queued = append(b.queued, l.url)
	}
	if len(b.queued) == 0 {
		b.step("Compress the page's images (for example with Squoosh) and serve them as WebP.")
	}
}

// optimise downloads the queued images and offers smaller copies: the same
// format re-encoded (scaled down when far bigger than shown) and WebP.
func (b *builder) optimise(ctx context.Context) {
	if b.d.FetchImage == nil || b.d.Save == nil {
		b.step("Compress these images (for example with Squoosh) and serve them as WebP: " + strings.Join(b.queued, ", "))
		return
	}
	shown := shownWidths(b.in.Content, b.in.URL)
	done, saved := 0, 0
	seen := map[string]bool{}
	for _, u := range b.queued {
		if done == maxOptimise || seen[u] {
			continue
		}
		seen[u] = true
		data, mime, err := b.d.FetchImage(ctx, u)
		if err != nil {
			b.step(fmt.Sprintf("%s could not be downloaded to optimise (%v); compress it by hand.", u, err))
			continue
		}
		out, err := optimiseImage(data, mime, shown[u])
		if err != nil {
			b.step(fmt.Sprintf("%s: %v; compress it by hand.", u, err))
			continue
		}
		base := strings.TrimSuffix(pathpkg.Base(urlPath(u)), pathpkg.Ext(urlPath(u)))
		if base == "" || base == "." || base == "/" {
			base = fmt.Sprintf("image-%d", done+1)
		}
		best := len(data)
		var picture []string
		if out.data != nil && len(out.data) < len(data)*9/10 {
			name := base + out.ext
			b.file(name, fmt.Sprintf("%s, %s (was %s)%s", name, human(len(out.data)), human(len(data)), out.note), out.mime, out.data, len(data))
			best = min(best, len(out.data))
		}
		if b.d.WebP != nil && out.img != nil {
			if w, err := b.d.WebP(ctx, out.encoded(), webpQuality); err == nil && len(w) < len(data)*9/10 {
				name := base + ".webp"
				b.file(name, fmt.Sprintf("%s, %s (was %s)", name, human(len(w)), human(len(data))), "image/webp", w, len(data))
				picture = append(picture, fmt.Sprintf(`<source srcset="%s" type="image/webp">`, escape(swapName(b.written(u), name))))
				best = min(best, len(w))
			}
		}
		if best < len(data) {
			done++
			saved += len(data) - best
			if len(picture) > 0 {
				orig := b.written(u)
				b.html("Serve the WebP copy to browsers that support it (wrap the <img>)",
					"<picture>\n  "+strings.Join(picture, "\n  ")+"\n  <img src=\""+escape(orig)+"\" …your current attributes…>\n</picture>")
			}
		} else {
			b.step(u + " is already well compressed; " + b.imgWhy + " — consider a smaller image.")
		}
	}
	if done > 0 {
		b.step(fmt.Sprintf("Replace %d image(s) with the optimised copies (same name, same place on the server), saving about %s.", done, human(saved)))
	}
}

type optimised struct {
	data      []byte
	mime, ext string
	note      string
	img       image.Image
	src       []byte
}

// encoded returns the image as PNG or JPEG bytes for the WebP encoder.
func (o *optimised) encoded() []byte {
	if o.data != nil {
		return o.data
	}
	return o.src
}

func optimiseImage(data []byte, mime string, shownWidth int) (*optimised, error) {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("not an image we can read (%s)", mime)
	}
	o := &optimised{src: data}
	bounds := img.Bounds()
	limit := maxImageEdge
	if shownWidth > 0 && shownWidth*2 < limit {
		limit = shownWidth * 2
	}
	if w := bounds.Dx(); w > limit {
		h := bounds.Dy() * limit / w
		dst := image.NewRGBA(image.Rect(0, 0, limit, h))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, bounds, draw.Over, nil)
		img = dst
		o.note = fmt.Sprintf(", scaled from %d to %d px wide", w, limit)
	}
	o.img = img
	var buf bytes.Buffer
	switch {
	case format == "png" && !opaque(img):
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		if err := enc.Encode(&buf, img); err != nil {
			return nil, err
		}
		o.mime, o.ext = "image/png", ".png"
	case format == "gif":
		return o, nil // animations: leave them; WebP may still help
	default:
		if err := jpeg.Encode(&buf, flatten(img), &jpeg.Options{Quality: jpegQuality}); err != nil {
			return nil, err
		}
		o.mime, o.ext = "image/jpeg", ".jpg"
		if format != "jpeg" {
			o.note += ", as JPEG (it has no transparency)"
		}
	}
	o.data = buf.Bytes()
	return o, nil
}

func opaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	return false
}

// flatten draws img on white, for JPEG.
func flatten(img image.Image) image.Image {
	if opaque(img) {
		return img
	}
	dst := image.NewRGBA(img.Bounds())
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, img.Bounds().Min, draw.Over)
	return dst
}

// shownWidths maps image URLs to the width attribute the page gives them.
func shownWidths(content []byte, pageURL string) map[string]int {
	out := map[string]int{}
	base, err := url.Parse(pageURL)
	if err != nil || len(content) == 0 {
		return out
	}
	doc, err := html.Parse(bytes.NewReader(content))
	if err != nil {
		return out
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "img" {
			if u, err := base.Parse(strings.TrimSpace(attr(n, "src"))); err == nil {
				if w, err := strconv.Atoi(strings.TrimSuffix(attr(n, "width"), "px")); err == nil && w > 0 {
					out[u.String()] = w
				}
			}
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(doc)
	return out
}

func (b *builder) file(name, label, mime string, data []byte, original int) {
	if b.d.Save == nil {
		return
	}
	if err := b.d.Save(context.Background(), name, data); err != nil {
		b.step(fmt.Sprintf("Could not store %s: %v", name, err))
		return
	}
	b.p.Files = append(b.p.Files, File{Name: name, Label: label, MIME: mime, Bytes: len(data), Original: original})
}

func urlPath(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return u
	}
	return p.Path
}

// swapName replaces the file name at the end of a src with name.
func swapName(src, name string) string {
	if i := strings.LastIndex(src, "/"); i >= 0 {
		return src[:i+1] + name
	}
	return name
}

func human(n int) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB", (n+512)>>10)
}
