package swarm

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hexilo/connectors/repo"
	"hexilo/engine/heal"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/skill"
	"hexilo/engine/store"
)

// scriptedModel answers each call with the next scripted fix.
type scriptedModel struct {
	answers []modelFix
	prompts []string
}

func (s *scriptedModel) Model(llm.Role) string { return "scripted" }
func (s *scriptedModel) Complete(_ context.Context, r llm.Request) (*llm.Response, error) {
	s.prompts = append(s.prompts, r.Prompt)
	a := s.answers[0]
	s.answers = s.answers[1:]
	b, _ := json.Marshal(a)
	return &llm.Response{Text: string(b), Model: "scripted"}, nil
}

type openBudget struct{ calls int }

func (b *openBudget) Allow(context.Context) (bool, error)      { return true, nil }
func (b *openBudget) Record(context.Context, queen.Call) error { b.calls++; return nil }

func fixOf(summary, path, content, testPath, test string) modelFix {
	var f modelFix
	f.Summary = summary
	f.Files = append(f.Files, struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}{path, content})
	f.Test.Path, f.Test.Content = testPath, test
	return f
}

const injectionTest = `const { test, before, after } = require("node:test");
const assert = require("node:assert");
const { openDb } = require("../src/db");
const { createApp } = require("../src/app");
let server, base;
before(async () => { server = createApp(openDb()); await new Promise((r) => server.listen(0, r)); base = "http://127.0.0.1:" + server.address().port; });
after(() => server.close());
test("search cannot be used to read other users' notes", async () => {
  const q = encodeURIComponent("' OR 1=1 OR title LIKE '");
  const rows = await (await fetch(base + "/search?q=" + q, { headers: { "x-user-id": "1" } })).json();
  assert.ok(Array.isArray(rows));
  assert.ok(rows.every((r) => [1, 2].includes(r.id)), JSON.stringify(rows));
});
`

// TestCodeFixProvenInSandbox prepares a fix for the sample's SQL injection
// with a scripted model: the first answer's test does not prove anything
// (it passes on the unfixed code) and is sent back; the second is proven.
func TestCodeFixProvenInSandbox(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1 to run sandbox tests")
	}
	d := &skill.DockerRunner{}
	if err := d.Available(context.Background()); err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	roots, _ := filepath.Abs("../../samples")
	src := filepath.Join(roots, "vulnerable-api")
	head, err := repo.Git(ctx, src, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	appJS, err := repo.Git(ctx, src, "show", head+":src/app.js")
	if err != nil {
		t.Fatal(err)
	}
	fixed := strings.Replace(appJS,
		`const sql = "SELECT id, title FROM notes WHERE owner_id = " + user + " AND title LIKE '%" + q + "%'";
      return send(res, 200, db.prepare(sql).all());`,
		`return send(res, 200, db.prepare("SELECT id, title FROM notes WHERE owner_id = ? AND title LIKE ?").all(user, "%" + q + "%"));`, 1)
	if fixed == appJS {
		t.Fatal("sample changed: replacement did not apply")
	}
	weak := strings.Replace(injectionTest, `"' OR 1=1 OR title LIKE '"`, `"Gro"`, 1)
	model := &scriptedModel{answers: []modelFix{
		fixOf("Use placeholders", "src/app.js", fixed+"\n", "test/search-injection.test.js", weak),
		fixOf("Use placeholders for the search query", "src/app.js", fixed+"\n", "test/search-injection.test.js", injectionTest),
	}}
	e := &Engine{RepoRoots: []string{roots}, WorkDir: t.TempDir(), Sandbox: &Sandbox{Docker: d}, Writer: &heal.Writer{Provider: model}}
	m := &mission.Mission{Source: mission.Source{Type: "repo", Path: "vulnerable-api", Test: "npm test", TestImage: mission.DefaultTestImage}}
	cell := &store.Cell{Key: "src/app.js", Type: "file", Context: map[string]any{"commit": head}}
	f := store.Finding{Skill: "semgrep", Title: "SQL query built by joining strings (SQL injection)", Evidence: []string{"src/app.js:45: return send(res, 200, db.prepare(sql).all());"}}

	budget := &openBudget{}
	prop, ch, err := e.prepareRepoFix(ctx, m, cell, f, heal.ActFixCode, budget)
	if err != nil {
		t.Fatal(err)
	}
	if ch == nil || !ch.Proven || prop.Apply != heal.ApplyBranch || budget.calls != 2 || ch.Attempts != 2 {
		t.Fatalf("not proven: apply %s calls %d change %+v", prop.Apply, budget.calls, ch)
	}
	if !strings.Contains(model.prompts[1], "PASSED on the current, unfixed code") {
		t.Fatalf("second prompt lacks feedback:\n%s", tailText(model.prompts[1], 600))
	}
	if ch.Before.Exit == 0 || ch.After.Exit != 0 || ch.Baseline.Exit != 0 {
		t.Fatalf("test runs: baseline %d before %d after %d", ch.Baseline.Exit, ch.Before.Exit, ch.After.Exit)
	}
	if !strings.Contains(ch.Diff, "+++ b/test/search-injection.test.js") || !strings.Contains(ch.Diff, "-      const sql =") {
		t.Fatalf("diff:\n%s", ch.Diff)
	}
	if !strings.Contains(model.prompts[0], "=== src/db.js (used by the file or its tests) ===") {
		t.Fatal("prompt lacks the imported file")
	}

	// A change that edits an existing test is rejected before any test runs.
	bad := fixOf("x", "test/app.test.js", "// gone\n", "test/new.test.js", "x")
	if _, err := checkModelFix(&bad, map[string][]byte{"test/app.test.js": []byte("y")}); err == nil {
		t.Fatal("editing existing tests allowed")
	}
}

// TestDependencyFixInSandbox upgrades minimist with npm (needs network).
func TestDependencyFixInSandbox(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1 to run sandbox tests")
	}
	d := &skill.DockerRunner{}
	if err := d.Available(context.Background()); err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	roots, _ := filepath.Abs("../../samples")
	head, _ := repo.Git(ctx, filepath.Join(roots, "vulnerable-api"), "rev-parse", "HEAD")
	e := &Engine{RepoRoots: []string{roots}, WorkDir: t.TempDir(), Sandbox: &Sandbox{Docker: d}}
	m := &mission.Mission{Source: mission.Source{Type: "repo", Path: "vulnerable-api", Test: "npm test", TestImage: mission.DefaultTestImage}}
	cell := &store.Cell{Key: "package-lock.json", Type: "file", Context: map[string]any{"commit": head}}
	f := store.Finding{Skill: "osv-scanner", Title: "minimist 1.2.5 has a known vulnerability",
		Evidence: []string{"package: minimist 1.2.5 (npm) in package-lock.json", "GHSA-xvch-5gv4-984h (CVE-2021-44906): Prototype Pollution", "fixed in: 1.2.6"}}
	prop, ch, err := e.prepareRepoFix(ctx, m, cell, f, heal.ActUpgradeDependency, nil)
	if err != nil {
		t.Fatal(err)
	}
	if ch == nil || !ch.Proven || prop.Apply != heal.ApplyBranch || prop.Action != heal.ActUpgradeDependency {
		t.Fatalf("proposal %+v change %+v", prop, ch)
	}
	if !strings.Contains(ch.Files["package.json"], `"minimist": "1.2.6"`) || !strings.Contains(ch.Files["package-lock.json"], "minimist-1.2.6.tgz") {
		t.Fatalf("files: %v", ch.Diff)
	}
}
