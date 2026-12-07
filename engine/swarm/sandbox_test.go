package swarm

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hexilo/connectors/repo"
	"hexilo/engine/skill"
)

// TestSandboxRunsSampleTests runs the sample repo's suite in the sandbox,
// then breaks a file and expects the suite to fail.
func TestSandboxRunsSampleTests(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1 to run sandbox tests")
	}
	d := &skill.DockerRunner{}
	if err := d.Available(context.Background()); err != nil {
		t.Skip(err)
	}
	ctx := context.Background()
	src, err := filepath.Abs("../../samples/vulnerable-api")
	if err != nil {
		t.Fatal(err)
	}
	w, err := repo.Checkout(ctx, src, "HEAD", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	files, err := w.Files(64 << 20)
	if err != nil {
		t.Fatal(err)
	}
	sb := &Sandbox{Docker: d}
	job := SandboxJob{Image: "node:22-bookworm-slim", Script: "npm test", Files: files, Collect: []string{"package.json", "missing.txt"}}
	res, err := sb.Run(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	if res.Exit != 0 || !strings.Contains(res.Log, "pass") {
		t.Fatalf("suite should pass: exit %d\n%s", res.Exit, res.Log)
	}
	if !strings.Contains(res.Files["package.json"], `"vulnerable-api"`) || res.Files["missing.txt"] != "" {
		t.Fatalf("collected: %v", res.Files)
	}

	files["src/db.js"] = []byte("throw new Error('broken')\n")
	if res, err = sb.Run(ctx, job); err != nil || res.Exit == 0 {
		t.Fatalf("broken suite should fail: exit %d err %v\n%s", res.Exit, err, res.Log)
	}

	job.Script = "node -e \"fetch('https://registry.npmjs.org').then(()=>console.log('ONLINE'),()=>console.log('OFFLINE'))\""
	if res, err = sb.Run(ctx, job); err != nil || !strings.Contains(res.Log, "OFFLINE") {
		t.Fatalf("network should be off: %v\n%s", err, res.Log)
	}
}
