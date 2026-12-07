package swarm

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"hexilo/engine/skill"
)

// Sandbox runs a customer repo's code (its tests, a package manager) in a
// throwaway container: non-root, no capabilities, memory/CPU/PID limits, and
// no network unless a job asks for it. The repo is copied in read-only and
// worked on in a private copy, so nothing the code does reaches the engine.
type Sandbox struct {
	Docker  *skill.DockerRunner
	Timeout time.Duration // per job; default 5 minutes
}

// SandboxJob is one script run over a copy of a repo.
type SandboxJob struct {
	Label   string
	Image   string
	Script  string            // shell script run from the repo's root
	Files   map[string][]byte // the repo: relative path -> content
	Network bool              // only for package managers fetching metadata
	Collect []string          // repo files to return after the script
}

// SandboxResult is what a job left behind.
type SandboxResult struct {
	Exit     int
	Log      string // the script's output, the last 32 KB
	Files    map[string]string
	Duration time.Duration
}

const sandboxLogBytes = 32 << 10

// Run copies the repo to a writable folder, runs the script there and
// returns its exit code, output and the collected files. A failing script is
// a result, not an error; errors mean the sandbox itself failed.
func (s *Sandbox) Run(ctx context.Context, job SandboxJob) (SandboxResult, error) {
	if s == nil || s.Docker == nil {
		return SandboxResult{}, errNoSandbox
	}
	timeout := s.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	files := make(map[string][]byte, len(job.Files)+1)
	for p, b := range job.Files {
		if err := skill.ValidateRef(p); err != nil {
			return SandboxResult{}, err
		}
		files["repo/"+p] = b
	}
	files["job.sh"] = []byte(job.Script + "\n")

	var collect strings.Builder
	for i, p := range job.Collect {
		if err := skill.ValidateRef(p); err != nil {
			return SandboxResult{}, err
		}
		// Collected files are written to /out/files/<n> so names need no escaping.
		fmt.Fprintf(&collect, "[ -f %s ] && cp %s /out/files/%d\n", shellQuote(p), shellQuote(p), i)
	}
	runner := "set -u\n" +
		"export HOME=/tmp/home CI=true NO_COLOR=1 npm_config_update_notifier=false npm_config_fund=false npm_config_audit=false\n" +
		"mkdir -p /tmp/home /out/files && cp -R /in/repo /tmp/w && chmod -R u+w /tmp/w && cd /tmp/w\n" +
		"sh /in/job.sh > /tmp/log.txt 2>&1\n" +
		"echo $? > /out/exit\n" +
		"tail -c " + strconv.Itoa(sandboxLogBytes) + " /tmp/log.txt > /out/log.txt\n" +
		collect.String() +
		"exit 0\n"

	label := job.Label
	if label == "" {
		label = "sandbox"
	}
	start := time.Now()
	out, err := s.Docker.Exec(ctx, skill.ContainerSpec{
		Label: label, Image: job.Image, Command: []string{"sh", "-c", runner},
		Network: job.Network, Memory: "1024m", CPUs: "1", PIDs: 256, Timeout: timeout,
	}, files, 16<<20)
	if err != nil {
		return SandboxResult{}, err
	}
	res := SandboxResult{Log: string(out["log.txt"]), Files: map[string]string{}, Duration: time.Since(start)}
	code := strings.TrimSpace(string(out["exit"]))
	if res.Exit, err = strconv.Atoi(code); err != nil {
		return res, fmt.Errorf("sandbox: the job did not report an exit code (%q)", code)
	}
	for i, p := range job.Collect {
		if b, ok := out["files/"+strconv.Itoa(i)]; ok {
			res.Files[p] = string(b)
		}
	}
	return res, nil
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
