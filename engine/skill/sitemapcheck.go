package skill

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// Site rule skills added for plan v0.6 Phase 2. They run on the one
// sitemap cell a website crawl makes (cell type "sitemap") and read what the
// crawler stored in its context; they need no network.
func siteBuiltins() []*Skill {
	return []*Skill{
		{
			Name:        "sitemap",
			Description: "XML sitemap: missing or unreadable, and listed URLs that fail, redirect or are blocked by robots.txt",
			Runner:      RunnerBuiltin,
			CellTypes:   []string{"sitemap"},
			Timeout:     5 * time.Second,
			fn:          sitemapCheck,
		},
	}
}

// maxEvidence caps the URLs quoted in one finding.
const maxEvidence = 20

func sitemapCheck(_ context.Context, cell Cell, _ []byte) ([]Finding, error) {
	ctx := cell.Context
	where := str(ctx["url"])
	if found, _ := ctx["found"].(bool); !found {
		status := intOf(ctx["status"])
		switch {
		case status == 404 || status == 410:
			return []Finding{{Severity: "low", Title: "No XML sitemap found",
				Evidence:     []string{fmt.Sprintf("%s → HTTP %d", where, status), "robots.txt names no sitemap"},
				SuggestedFix: "Publish a sitemap.xml listing the pages you want in search results, and add a Sitemap: line to robots.txt",
				Confidence:   0.8}}, nil
		default:
			reason := str(ctx["error"])
			if reason == "" {
				reason = fmt.Sprintf("HTTP %d", status)
			}
			ev := []string{fmt.Sprintf("%s → %s", where, reason)}
			ev = append(ev, results(ctx["failed_files"])...)
			return []Finding{{Severity: "medium", Title: "The XML sitemap could not be read",
				Evidence: capList(ev), SuggestedFix: "Make the sitemap answer 200 with valid sitemap XML", Confidence: 0.7}}, nil
		}
	}

	var out []Finding
	if failed := results(ctx["failed_files"]); len(failed) > 0 {
		out = append(out, Finding{Severity: "medium",
			Title:        fmt.Sprintf("%d sitemap file(s) could not be read", len(failed)),
			Evidence:     capList(failed),
			SuggestedFix: "Fix or remove these sitemap files, and the index or robots.txt line that points at them",
			Confidence:   0.8})
	}

	var broken, redirected []string
	raw, _ := ctx["problems"].([]any)
	for _, r := range raw {
		m, ok := r.(map[string]any)
		if !ok {
			continue
		}
		status := intOf(m["status"])
		hops, _ := m["redirects"].([]any)
		switch {
		case str(m["error"]) != "" || status >= 400:
			broken = append(broken, result(m))
		case len(hops) > 0 || (status >= 300 && status < 400):
			redirected = append(redirected, result(m))
		}
	}
	if len(broken) > 0 {
		out = append(out, Finding{Severity: "medium",
			Title:        fmt.Sprintf("%d URL(s) in the sitemap answer with an error", len(broken)),
			Evidence:     capList(broken),
			SuggestedFix: "Remove these URLs from the sitemap, or restore the pages (or redirect them and list the new address)",
			Confidence:   0.95})
	}
	if len(redirected) > 0 {
		out = append(out, Finding{Severity: "low",
			Title:        fmt.Sprintf("%d URL(s) in the sitemap redirect", len(redirected)),
			Evidence:     capList(redirected),
			SuggestedFix: "List the final address of each page, not one that redirects",
			Confidence:   0.85})
	}
	if blocked := strs(ctx["blocked"]); len(blocked) > 0 {
		out = append(out, Finding{Severity: "medium",
			Title:        fmt.Sprintf("%d URL(s) in the sitemap are blocked by robots.txt", len(blocked)),
			Evidence:     capList(blocked),
			SuggestedFix: "Either allow these pages in robots.txt or take them out of the sitemap: the two disagree",
			Confidence:   0.9})
	}
	if n := intOf(ctx["other_host"]); n > 0 {
		out = append(out, Finding{Severity: "low",
			Title:        fmt.Sprintf("%d URL(s) in the sitemap are on another host", n),
			Evidence:     []string{"a sitemap may only list pages on its own host (" + where + ")"},
			SuggestedFix: "List only this site's pages; give the other host its own sitemap",
			Confidence:   0.7})
	}
	return out, nil
}

func result(m map[string]any) string {
	reason := str(m["error"])
	if reason == "" {
		reason = fmt.Sprintf("HTTP %d", intOf(m["status"]))
	}
	if hops, _ := m["redirects"].([]any); len(hops) > 0 {
		reason = fmt.Sprintf("redirects to %s", str(hops[len(hops)-1]))
	}
	return fmt.Sprintf("%s → %s", str(m["url"]), reason)
}

func results(v any) []string {
	raw, _ := v.([]any)
	var out []string
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, result(m))
		}
	}
	sort.Strings(out)
	return out
}

func strs(v any) []string {
	raw, _ := v.([]any)
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		if s := str(r); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func intOf(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

func capList(ss []string) []string {
	if len(ss) <= maxEvidence {
		return ss
	}
	return append(ss[:maxEvidence:maxEvidence], fmt.Sprintf("... and %d more", len(ss)-maxEvidence))
}
