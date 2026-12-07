// codescan wraps Semgrep, gitleaks and OSV-Scanner in the Swarm skill
// contract as a long-running worker (engine/skill/worker.go): for each cell
// on stdin it writes the file to an empty scan folder, runs one tool on it,
// and answers on stdout.
//
//	codescan semgrep | gitleaks | osv
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

type cell struct {
	Ref     string         `json:"ref"`
	Context map[string]any `json:"context"`
}

type finding struct {
	Severity     string   `json:"severity"`
	Title        string   `json:"title"`
	Evidence     []string `json:"evidence"`
	SuggestedFix string   `json:"suggested_fix"`
	Confidence   float64  `json:"confidence"`
}

func main() {
	if len(os.Args) != 2 {
		fail(errors.New("usage: codescan semgrep|gitleaks|osv"))
	}
	tool := os.Args[1]
	if tool != "semgrep" && tool != "gitleaks" && tool != "osv" {
		fail(fmt.Errorf("unknown tool %q", tool))
	}
	if err := serve(tool, os.Stdin, os.Stdout); err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "codescan:", err)
	os.Exit(1)
}

// serve is the worker contract (engine/skill/worker.go): one JSON request
// per stdin line, one "@swarm "-prefixed JSON response per stdout line,
// until stdin closes. Tools' own output never reaches stdout.
func serve(tool string, in io.Reader, out io.Writer) error {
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
		} else if findings, err := scan(tool, req.Cell, req.Content); err != nil {
			resp["id"], resp["error"] = req.ID, err.Error()
		} else {
			resp["id"], resp["findings"] = req.ID, findings
		}
		b, _ := json.Marshal(resp)
		if _, err := fmt.Fprintf(out, "@swarm %s\n", b); err != nil {
			return err
		}
	}
	return sc.Err()
}

// scan runs one tool on one cell. Every cell starts from an empty scan
// folder: gitleaks scans the whole folder, so files left from an earlier
// cell would be reported against this one.
func scan(tool string, c cell, content []byte) ([]finding, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := os.RemoveAll(scanDir); err != nil {
		return nil, err
	}
	_ = os.Remove(gitleaksReport)
	defer os.RemoveAll(scanDir)
	file, rel, err := load(c, content)
	if err != nil {
		return nil, err
	}
	var out []finding
	switch tool {
	case "semgrep":
		out, err = runSemgrep(ctx, file, rel)
	case "gitleaks":
		out, err = runGitleaks(ctx, file, rel)
	case "osv":
		out, err = runOSV(ctx, file, rel)
	}
	if out == nil {
		out = []finding{}
	}
	return out, err
}

const (
	scanDir        = "/tmp/scan"
	gitleaksReport = "/tmp/gitleaks.json"
)

// load writes the cell's content to /tmp/scan/<repo path>, so tools see its
// real name and extension. It returns that file and the repo path.
func load(c cell, content []byte) (string, string, error) {
	rel, _ := c.Context["path"].(string)
	if rel == "" {
		rel = path.Base(c.Ref)
	}
	if path.IsAbs(rel) || path.Clean(rel) != rel || strings.HasPrefix(rel, "..") {
		return "", "", fmt.Errorf("bad path %q", rel)
	}
	dst := filepath.Join(scanDir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", "", err
	}
	return dst, rel, os.WriteFile(dst, content, 0o644)
}

// run executes a tool; exit codes in ok are not errors (tools signal "found
// something" with an exit code).
func run(ctx context.Context, ok []int, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		for _, c := range ok {
			if ee.ExitCode() == c {
				return out.Bytes(), nil
			}
		}
	}
	if err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 800 {
			msg = msg[len(msg)-800:]
		}
		return nil, fmt.Errorf("%s: %v: %s", name, err, msg)
	}
	return out.Bytes(), nil
}

func lineAt(file string, n int) string {
	b, err := os.ReadFile(file)
	if err != nil || n < 1 {
		return ""
	}
	lines := strings.Split(string(b), "\n")
	if n > len(lines) {
		return ""
	}
	l := strings.TrimSpace(lines[n-1])
	if len(l) > 300 {
		l = l[:300] + "…"
	}
	return l
}

// ---------- semgrep ----------

type semgrepOut struct {
	Results []struct {
		CheckID string `json:"check_id"`
		Start   struct {
			Line int `json:"line"`
		} `json:"start"`
		Extra struct {
			Message  string         `json:"message"`
			Severity string         `json:"severity"`
			Metadata map[string]any `json:"metadata"`
		} `json:"extra"`
	} `json:"results"`
	Errors []struct {
		Message string `json:"message"`
		Level   string `json:"level"`
	} `json:"errors"`
}

func runSemgrep(ctx context.Context, file, rel string) ([]finding, error) {
	raw, err := run(ctx, []int{1}, "semgrep", "scan", "--config", "/rules", "--json", "--quiet",
		"--metrics=off", "--disable-version-check", "--no-git-ignore", "--timeout", "60", file)
	if err != nil {
		return nil, err
	}
	var r semgrepOut
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("semgrep output: %w", err)
	}
	for _, e := range r.Errors {
		if e.Level == "error" {
			return nil, fmt.Errorf("semgrep: %s", e.Message)
		}
	}
	// One finding per rule, listing every line it matched.
	byRule := map[string]*finding{}
	var order []string
	for _, res := range r.Results {
		f, ok := byRule[res.CheckID]
		if !ok {
			title, _ := res.Extra.Metadata["title"].(string)
			if title == "" {
				title = res.CheckID
			}
			cs, _ := res.Extra.Metadata["confidence"].(string) // semgrep allows no floats in metadata
			conf, _ := strconv.ParseFloat(cs, 64)
			if conf <= 0 || conf > 1 {
				conf = 0.7
			}
			sev := map[string]string{"ERROR": "high", "WARNING": "medium", "INFO": "low"}[res.Extra.Severity]
			if sev == "" {
				sev = "medium"
			}
			f = &finding{Severity: sev, Title: title, SuggestedFix: res.Extra.Message, Confidence: conf}
			if cwe, _ := res.Extra.Metadata["cwe"].(string); cwe != "" {
				f.Evidence = append(f.Evidence, "rule: "+res.CheckID+" ("+cwe+")")
			}
			byRule[res.CheckID] = f
			order = append(order, res.CheckID)
		}
		f.Evidence = append(f.Evidence, fmt.Sprintf("%s:%d: %s", rel, res.Start.Line, lineAt(file, res.Start.Line)))
	}
	out := make([]finding, 0, len(order))
	for _, id := range order {
		out = append(out, *byRule[id])
	}
	return out, nil
}

// ---------- gitleaks ----------

type leak struct {
	RuleID      string `json:"RuleID"`
	Description string `json:"Description"`
	StartLine   int    `json:"StartLine"`
	Match       string `json:"Match"`
}

func runGitleaks(ctx context.Context, file, rel string) ([]finding, error) {
	report := gitleaksReport
	if _, err := run(ctx, nil, "gitleaks", "detect", "--no-git", "--no-banner", "--redact", "--exit-code", "0",
		"--log-level", "error", "--source", filepath.Dir(file), "--report-format", "json", "--report-path", report); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		return nil, err
	}
	var leaks []leak
	if err := json.Unmarshal(raw, &leaks); err != nil {
		return nil, fmt.Errorf("gitleaks report: %w", err)
	}
	var out []finding
	for _, l := range leaks {
		what := shortDescription(l.Description)
		if what == "" {
			what = l.RuleID
		}
		// The match is redacted by gitleaks; mask it again in case a rule missed it.
		out = append(out, finding{
			Severity: "high",
			Title:    "Secret written into the code (" + what + ")",
			Evidence: []string{
				fmt.Sprintf("%s:%d: %s", rel, l.StartLine, mask(l.Match)),
				"rule: " + l.RuleID,
			},
			SuggestedFix: "Treat the value as leaked: replace it (rotate it) where it is issued, then read it from an " +
				"environment variable or a secrets manager instead of the code.",
			Confidence: 0.8,
		})
	}
	return out, nil
}

// shortDescription turns "Detected a Generic API Key, potentially exposing
// ..." into "Generic API Key".
func shortDescription(d string) string {
	if i := strings.IndexAny(d, ",.;"); i > 0 {
		d = d[:i]
	}
	for _, p := range []string{"Detected an ", "Detected a ", "Identified an ", "Identified a ", "Found an ", "Found a "} {
		d = strings.TrimPrefix(d, p)
	}
	return strings.TrimSpace(d)
}

// mask keeps the first characters of anything that still looks like a value.
func mask(s string) string {
	if strings.Contains(s, "REDACTED") {
		return s
	}
	if len(s) > 12 {
		return s[:6] + "…[redacted]"
	}
	return "[redacted]"
}

// ---------- osv-scanner ----------

type osvOut struct {
	Results []struct {
		Packages []struct {
			Package struct {
				Name      string `json:"name"`
				Version   string `json:"version"`
				Ecosystem string `json:"ecosystem"`
			} `json:"package"`
			Vulnerabilities []struct {
				ID       string   `json:"id"`
				Aliases  []string `json:"aliases"`
				Summary  string   `json:"summary"`
				Affected []struct {
					Package struct {
						Name string `json:"name"`
					} `json:"package"`
					Ranges []struct {
						Events []map[string]string `json:"events"`
					} `json:"ranges"`
				} `json:"affected"`
				DatabaseSpecific map[string]any `json:"database_specific"`
			} `json:"vulnerabilities"`
			Groups []struct {
				IDs         []string `json:"ids"`
				MaxSeverity string   `json:"max_severity"`
			} `json:"groups"`
		} `json:"packages"`
	} `json:"results"`
}

func runOSV(ctx context.Context, file, rel string) ([]finding, error) {
	// 1 = vulnerabilities found; 128 = no packages in the file.
	raw, err := run(ctx, []int{1, 128}, "osv-scanner", "--format", "json", "--lockfile", file)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil
	}
	var r osvOut
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("osv-scanner output: %w", err)
	}
	var out []finding
	for _, res := range r.Results {
		for _, p := range res.Packages {
			if len(p.Vulnerabilities) == 0 {
				continue
			}
			name, ver := p.Package.Name, p.Package.Version
			score := 0.0
			for _, g := range p.Groups {
				if s, err := strconv.ParseFloat(g.MaxSeverity, 64); err == nil && s > score {
					score = s
				}
			}
			sev := severityFromScore(score)
			ev := []string{fmt.Sprintf("package: %s %s (%s) in %s", name, ver, p.Package.Ecosystem, rel)}
			var fixed []string
			for _, v := range p.Vulnerabilities {
				if score == 0 {
					if s, _ := v.DatabaseSpecific["severity"].(string); s != "" {
						sev = maxSeverity(sev, map[string]string{"CRITICAL": "critical", "HIGH": "high", "MODERATE": "medium", "MEDIUM": "medium", "LOW": "low"}[strings.ToUpper(s)])
					}
				}
				ids := v.ID
				if len(v.Aliases) > 0 {
					ids += " (" + strings.Join(v.Aliases, ", ") + ")"
				}
				ev = append(ev, ids+": "+v.Summary)
				if f := fixedVersion(v.Affected, name, ver); f != "" {
					fixed = append(fixed, f)
				}
			}
			fix := highest(fixed)
			title := fmt.Sprintf("%s %s has known vulnerabilities", name, ver)
			if len(p.Vulnerabilities) == 1 {
				title = fmt.Sprintf("%s %s has a known vulnerability", name, ver)
			}
			f := finding{Severity: sev, Title: title, Evidence: ev, Confidence: 0.95}
			if fix != "" {
				f.Evidence = append(f.Evidence, "fixed in: "+fix)
				f.SuggestedFix = fmt.Sprintf("Upgrade %s to %s or later.", name, fix)
			} else {
				f.SuggestedFix = fmt.Sprintf("No fixed version of %s is listed yet; replace the package or limit its use.", name)
			}
			out = append(out, f)
		}
	}
	return out, nil
}

func severityFromScore(s float64) string {
	switch {
	case s >= 9:
		return "critical"
	case s >= 7:
		return "high"
	case s >= 4:
		return "medium"
	case s > 0:
		return "low"
	}
	return "medium"
}

var sevRank = map[string]int{"low": 1, "medium": 2, "high": 3, "critical": 4}

func maxSeverity(a, b string) string {
	if sevRank[b] > sevRank[a] {
		return b
	}
	return a
}

// fixedVersion is the first "fixed" event after the installed version.
func fixedVersion(affected []struct {
	Package struct {
		Name string `json:"name"`
	} `json:"package"`
	Ranges []struct {
		Events []map[string]string `json:"events"`
	} `json:"ranges"`
}, name, installed string) string {
	var cands []string
	for _, a := range affected {
		if a.Package.Name != "" && a.Package.Name != name {
			continue
		}
		for _, r := range a.Ranges {
			for _, e := range r.Events {
				if f := e["fixed"]; f != "" && compareVersions(f, installed) > 0 {
					cands = append(cands, f)
				}
			}
		}
	}
	sort.Slice(cands, func(i, j int) bool { return compareVersions(cands[i], cands[j]) < 0 })
	if len(cands) == 0 {
		return ""
	}
	return cands[0]
}

func highest(vs []string) string {
	best := ""
	for _, v := range vs {
		if best == "" || compareVersions(v, best) > 0 {
			best = v
		}
	}
	return best
}

// compareVersions compares dotted numeric versions; pre-release suffixes are ignored.
func compareVersions(a, b string) int {
	pa, pb := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(strings.SplitN(pa[i], "-", 2)[0])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(strings.SplitN(pb[i], "-", 2)[0])
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}
