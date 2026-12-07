// todo-marker is a sample container skill. It follows the skill contract:
// read /in/cell.json and the cell's content at /in/<ref>, write
// /out/findings.json. It flags TODO/FIXME/XXX markers left in text.
//
// Upper-case markers are reported with high confidence. A lower-case "todo"
// is often just a word, so it is reported with low confidence: the queen's
// confidence rule rejects it, which exercises the false-alarm path.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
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
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "todo-marker:", err)
		os.Exit(1)
	}
}

func run() error {
	raw, err := os.ReadFile("/in/cell.json")
	if err != nil {
		return err
	}
	var c cell
	if err := json.Unmarshal(raw, &c); err != nil {
		return fmt.Errorf("parse cell.json: %w", err)
	}
	content, err := os.ReadFile(path.Join("/in", c.Ref))
	if err != nil {
		return err
	}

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
	out, err := json.Marshal(findings)
	if err != nil {
		return err
	}
	return os.WriteFile("/out/findings.json", out, 0o644)
}
