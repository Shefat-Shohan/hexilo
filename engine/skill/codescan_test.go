package skill

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestCodeSecuritySkills runs semgrep, gitleaks and osv-scanner on the
// sample repo's planted issues (osv-scanner needs network for osv.dev).
func TestCodeSecuritySkills(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1 to run container skill tests")
	}
	d := &DockerRunner{}
	if err := d.Available(context.Background()); err != nil {
		t.Skip(err)
	}
	r := NewRegistry()
	if err := r.LoadManifests("../../skills"); err != nil {
		t.Fatal(err)
	}
	ex := &Executor{Docker: d}
	cases := []struct{ skill, file, want string }{
		{"semgrep", "src/app.js", "SQL query built by joining strings"},
		{"gitleaks", "src/config.js", "Secret written into the code"},
		{"osv-scanner", "package-lock.json", "minimist 1.2.5 has"},
		{"semgrep", "src/db.js", ""},
		{"gitleaks", "src/app.js", ""},
	}
	for _, c := range cases {
		s, _ := r.Get(c.skill)
		content, err := os.ReadFile("../../samples/vulnerable-api/" + c.file)
		if err != nil {
			t.Fatal(err)
		}
		cell := Cell{CellID: "1", Type: "file", Ref: "repos/run_1/files/" + c.file, Context: map[string]any{"path": c.file}}
		out, err := ex.Run(context.Background(), s, cell, content)
		if err != nil {
			t.Fatalf("%s on %s: %v", c.skill, c.file, err)
		}
		var titles []string
		for _, f := range out {
			titles = append(titles, f.Title)
			t.Logf("%s %s: [%s] %s %v fix=%q", c.skill, c.file, f.Severity, f.Title, f.Evidence, f.SuggestedFix)
			if strings.Contains(strings.Join(f.Evidence, " "), "9f4c2e7a1b8d3f6e") {
				t.Errorf("secret value leaked into evidence")
			}
		}
		got := strings.Join(titles, " | ")
		if c.want == "" && len(out) != 0 || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s on %s: got %q, want %q", c.skill, c.file, got, c.want)
		}
	}
}
