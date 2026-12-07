package skill

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestExecReturnsOutFolder runs a busybox container that copies its input to
// /out under another name, and checks every output file comes back.
func TestExecReturnsOutFolder(t *testing.T) {
	if os.Getenv("SWARM_DOCKER_TESTS") != "1" {
		t.Skip("set SWARM_DOCKER_TESTS=1 to run Docker tests")
	}
	d := &DockerRunner{}
	if err := d.Available(context.Background()); err != nil {
		t.Skip(err)
	}
	out, err := d.Exec(context.Background(), ContainerSpec{
		Label: "exec-test", Image: "busybox:1.36", Timeout: 30 * time.Second,
		Command: []string{"sh", "-c", "cp /in/job.json /out/a.json && mkdir /out/pages && echo hi > /out/pages/1.html"},
	}, map[string][]byte{"job.json": []byte(`{"x":1}`)}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(out["a.json"]) != `{"x":1}` || string(out["pages/1.html"]) != "hi\n" || len(out) != 2 {
		t.Fatalf("out: %q", out)
	}
	if _, err := d.Exec(context.Background(), ContainerSpec{
		Label: "exec-test", Image: "busybox:1.36", Timeout: 30 * time.Second,
		Command: []string{"sh", "-c", "head -c 3000 /dev/zero > /out/big"},
	}, nil, 1000); err == nil {
		t.Fatal("output over the limit accepted")
	}
}
