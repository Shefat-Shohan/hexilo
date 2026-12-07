package report

import (
	_ "embed"
	"fmt"
	"html/template"
	"io"
	"strings"
)

//go:embed report.html.tmpl
var htmlTemplate string

var page = template.Must(template.New("report").Funcs(template.FuncMap{
	"usd":   func(v float64) string { return fmt.Sprintf("$%.4f", v) },
	"upper": strings.ToUpper,
	"label": func(s string) string { return strings.ReplaceAll(s, "_", " ") },
	"fixLabel": func(f *FixRef) string {
		if f == nil {
			return ""
		}
		switch f.State {
		case "proposed":
			return "fix ready, waiting for approval"
		case "approved", "applied":
			return "being applied and re-checked"
		case "failed":
			return "not healed: the re-check still finds it"
		case "lifted":
			return "bandage lifted"
		}
		return f.State
	},
	"plural": func(n int, word string) string {
		if n == 1 {
			return fmt.Sprintf("%d %s", n, word)
		}
		return fmt.Sprintf("%d %ss", n, word)
	},
}).Parse(htmlTemplate))

// WriteHTML renders the report as one self-contained HTML page (no scripts,
// no external files), laid out to print well, so "Save as PDF" gives a PDF.
func WriteHTML(w io.Writer, r *Report) error {
	return page.Execute(w, r)
}
