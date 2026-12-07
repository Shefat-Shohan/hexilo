package repo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func gitRepo(t *testing.T, root string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(root, "app")
	for p, c := range files {
		full := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "init"}} {
		if _, err := Git(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestResolveWalkAndBranch(t *testing.T) {
	root := t.TempDir()
	src := gitRepo(t, root, map[string]string{
		"src/app.js":              "app.get('/x', (req, res) => db.query('SELECT * FROM t WHERE id=' + req.params.id))\n",
		"src/util.js":             "module.exports = (a, b) => a + b\n",
		"package-lock.json":       "{}\n",
		"node_modules/x/index.js": "ignored\n",
		"logo.png":                "\x00\x01binary",
		"README.md":               "docs are not checked\n",
	})
	if _, err := Resolve([]string{root}, "../etc"); err == nil {
		t.Fatal("traversal allowed")
	}
	if _, err := Resolve([]string{t.TempDir()}, src); err == nil {
		t.Fatal("absolute path outside the roots allowed")
	}
	got, err := Resolve([]string{root}, "app")
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	clone := filepath.Join(t.TempDir(), "c")
	commit, err := Clone(ctx, got, clone)
	if err != nil || len(commit) != 40 {
		t.Fatalf("clone: %q %v", commit, err)
	}
	files, err := Walk(clone, 0)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path+":"+f.Kind)
	}
	if strings.Join(paths, " ") != "package-lock.json:manifest src/app.js:code src/util.js:code" {
		t.Fatalf("walk order: %v", paths)
	}

	w, err := Checkout(ctx, src, commit, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := w.Write(map[string]string{"../evil": "x"}); err == nil {
		t.Fatal("escaping write allowed")
	}
	if err := w.Write(map[string]string{"src/util.js": "module.exports = (a, b) => a - b\n", "test/util.test.js": "// new\n"}); err != nil {
		t.Fatal(err)
	}
	diff, err := w.Diff(ctx)
	if err != nil || !strings.Contains(diff, "+module.exports = (a, b) => a - b") || !strings.Contains(diff, "test/util.test.js") {
		t.Fatalf("diff: %v\n%s", err, diff)
	}
	if _, err := w.CommitAndPush(ctx, "swarm/fix-1", "Fix util"); err != nil {
		t.Fatal(err)
	}
	if out, err := Git(ctx, src, "log", "--oneline", "swarm/fix-1"); err != nil || !strings.Contains(out, "Fix util") {
		t.Fatalf("branch not in source: %q %v", out, err)
	}
	if b, _ := os.ReadFile(filepath.Join(src, "src", "util.js")); !strings.Contains(string(b), "a + b") {
		t.Fatal("source working tree changed")
	}
}
