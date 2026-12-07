// todo-marker is a sample container skill. It runs as a long-running worker
// (engine/skill/worker.go): one cell per stdin line, one "@swarm" response
// per stdout line, until stdin closes. It flags TODO/FIXME/XXX markers.
//
// Upper-case markers are reported with high confidence. A lower-case "todo"
// is often just a word, so it is reported with low confidence: the queen's
// confidence rule rejects it, which exercises the false-alarm path.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

type cell struct {
	CellID  string         `json:"cell_id"`
	Type    string         `json:"type"`
	Ref     string         `json:"ref"`
	Context map[string]any `json:"context"`
}

type finding struct {
	Skill        string   `json:"skill"`
	Severity     string   `json:"severity"`
	Title        string   `json:"title"`
	Evidence     []string `json:"evidence"`
	SuggestedFix string   `json:"suggested_fix"`
	Confidence   float64  `json:"confidence"`
}

var (
	strong = regexp.MustCompile(`\b(TODO|FIXME|XXX)\b`)
	weak   = regexp.MustCompile(`\btodo\b`)
)

func main() {
	if err := serve(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "todo-marker:", err)
		os.Exit(1)
	}
}

// serve is the worker contract: one JSON request per stdin line, one
// "@swarm "-prefixed JSON response per stdout line, until stdin closes.
func serve(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	for sc.Scan() {
		var req struct {
			ID      int64  `json:"id"`
			Cell    cell   `json:"cell"`
			Content []byte `json:"content"`
		}
		resp := map[string]any{}
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			resp["id"], resp["error"] = -1, "bad request: "+err.Error()
		} else {
			resp["id"], resp["findings"] = req.ID, check(req.Content)
		}
		b, _ := json.Marshal(resp)
		if _, err := fmt.Fprintf(out, "@swarm %s\n", b); err != nil {
			return err
		}
	}
	return sc.Err()
}

func check(content []byte) []finding {
	var strongHits, weakHits []string
	for n, line := range strings.Split(string(content), "\n") {
		if strong.MatchString(line) {
			strongHits = append(strongHits, fmt.Sprintf("line %d: %s", n+1, strings.TrimSpace(line)))
		} else if weak.MatchString(line) {
			weakHits = append(weakHits, fmt.Sprintf("line %d: %s", n+1, strings.TrimSpace(line)))
		}
	}

	findings := []finding{}
	if len(strongHits) > 0 {
		findings = append(findings, finding{
			Skill: "todo-marker", Severity: "medium",
			Title:        fmt.Sprintf("%d unfinished marker(s) left in text", len(strongHits)),
			Evidence:     strongHits,
			SuggestedFix: "Finish or remove the TODO/FIXME text before publishing",
			Confidence:   0.9,
		})
	}
	if len(weakHits) > 0 {
		findings = append(findings, finding{
			Skill: "todo-marker", Severity: "low",
			Title:        "Possible unfinished marker (lower-case \"todo\")",
			Evidence:     weakHits,
			SuggestedFix: "Check whether this is a leftover note",
			Confidence:   0.35,
		})
	}
	return findings
}
