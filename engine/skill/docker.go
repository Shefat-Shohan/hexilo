package skill

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DockerRunner runs container skills through the docker CLI.
//
// Files are copied in and out with `docker cp` rather than bind mounts, so it
// works the same when the engine itself runs in a container (no host-path
// mapping). Inside the skill container:
//
//	/in/cell.json   the contract input        (owned by root, read-only to the skill)
//	/in/<ref>       the cell's content         (owned by root, read-only to the skill)
//	/out/           the only writable folder; the skill writes /out/findings.json
//
// The skill runs as nobody (65534), with all capabilities dropped,
// no-new-privileges, memory/CPU/PID limits, and no network unless declared.
type DockerRunner struct {
	Bin string // docker binary, default "docker"

	mu    sync.Mutex
	ready map[string]bool // images known to exist
}

const (
	skillUID       = 65534
	maxOutputBytes = 4 << 20
)

func (d *DockerRunner) bin() string {
	if d.Bin == "" {
		return "docker"
	}
	return d.Bin
}

// Available reports whether the docker daemon answers.
func (d *DockerRunner) Available(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, d.bin(), "version", "--format", "{{.Server.Version}}").CombinedOutput(); err != nil {
		return fmt.Errorf("docker not available: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// EnsureImage builds the skill image from its build folder if it is missing.
func (d *DockerRunner) EnsureImage(ctx context.Context, s *Skill) error {
	return d.ensure(ctx, s.Name, s.Image, s.buildDir)
}

func (d *DockerRunner) ensure(ctx context.Context, label, image, buildDir string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ready[image] {
		return nil
	}
	if err := exec.CommandContext(ctx, d.bin(), "image", "inspect", image).Run(); err != nil {
		if buildDir == "" {
			// No Dockerfile: a published image (e.g. a repo's test image).
			slog.Info("pulling image", "for", label, "image", image)
			if out, err := exec.CommandContext(ctx, d.bin(), "pull", "-q", image).CombinedOutput(); err != nil {
				return fmt.Errorf("%s: image %s not found and could not be pulled: %v: %s", label, image, err, tail(out))
			}
		} else {
			slog.Info("building skill image", "skill", label, "image", image, "dir", buildDir)
			out, err := exec.CommandContext(ctx, d.bin(), "build", "-q", "-t", image, buildDir).CombinedOutput()
			if err != nil {
				return fmt.Errorf("skill %s: build image: %v: %s", label, err, tail(out))
			}
		}
	}
	if d.ready == nil {
		d.ready = map[string]bool{}
	}
	d.ready[image] = true
	return nil
}

// Run executes one skill on one cell. ctx carries the hard timeout.
func (d *DockerRunner) Run(ctx context.Context, s *Skill, cell Cell, content []byte) ([]Finding, error) {
	if err := d.EnsureImage(ctx, s); err != nil {
		return nil, err
	}
	input, err := inputArchive(cell, content)
	if err != nil {
		return nil, err
	}
	out, err := d.exec(ctx, ContainerSpec{
		Label: s.Name, Image: s.Image, Command: s.Command, Network: s.Network,
		Memory: s.Memory, CPUs: s.CPUs, PIDs: s.PIDs, Timeout: s.Timeout,
	}, input, "/out/findings.json", maxOutputBytes)
	if err != nil {
		return nil, err
	}
	raw, err := firstFile(bytes.NewReader(out), maxOutputBytes)
	if err != nil {
		return nil, fmt.Errorf("skill %s: read output: %w", s.Name, err)
	}
	var findings []Finding
	if err := json.Unmarshal(raw, &findings); err != nil {
		return nil, fmt.Errorf("skill %s: findings.json is not a JSON array of findings: %w", s.Name, err)
	}
	return findings, nil
}

// ContainerSpec describes one sandboxed container run.
type ContainerSpec struct {
	Label   string // for names, labels and errors
	Image   string
	Build   string // Dockerfile folder, built if the image is missing
	Command []string
	Network bool
	Memory  string
	CPUs    string
	PIDs    int
	Timeout time.Duration // covers execution only, not image build or copying
}

// Exec runs a container under the same sandbox as skills. files are written
// read-only under /in; everything the container writes to /out is returned,
// keyed by path relative to /out, up to maxBytes in total.
func (d *DockerRunner) Exec(ctx context.Context, spec ContainerSpec, files map[string][]byte, maxBytes int64) (map[string][]byte, error) {
	if err := d.ensure(ctx, spec.Label, spec.Image, spec.Build); err != nil {
		return nil, err
	}
	input, err := archive(files)
	if err != nil {
		return nil, err
	}
	out, err := d.exec(ctx, spec, input, "/out/.", maxBytes)
	if err != nil {
		return nil, err
	}
	return readDir(bytes.NewReader(out), maxBytes)
}

// exec creates the container, copies input to "/", runs it under the
// timeout, and returns `docker cp` of outPath as a tar archive.
func (d *DockerRunner) exec(ctx context.Context, spec ContainerSpec, input []byte, outPath string, maxBytes int64) ([]byte, error) {
	name := "swarm-skill-" + spec.Label + "-" + randomID()
	pids := spec.PIDs
	if pids <= 0 {
		pids = 128 // 0 would mean unlimited to docker
	}
	memory, cpus := spec.Memory, spec.CPUs
	if memory == "" {
		memory = "256m"
	}
	if cpus == "" {
		cpus = "1"
	}

	args := []string{"create", "--name", name,
		"--user", fmt.Sprintf("%d:%d", skillUID, skillUID),
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--memory", memory,
		"--cpus", cpus,
		"--pids-limit", strconv.Itoa(pids),
		"--label", "swarm.skill=" + spec.Label,
	}
	if !spec.Network {
		args = append(args, "--network", "none")
	}
	args = append(args, spec.Image)
	args = append(args, spec.Command...)
	if out, err := exec.CommandContext(ctx, d.bin(), args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("skill %s: create container: %v: %s", spec.Label, err, tail(out))
	}
	// Always remove, even after a timeout (ctx may already be cancelled).
	defer func() {
		rmCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = exec.CommandContext(rmCtx, d.bin(), "rm", "-f", name).Run()
	}()

	cp := exec.CommandContext(ctx, d.bin(), "cp", "-a", "-", name+":/")
	cp.Stdin = bytes.NewReader(input)
	if out, err := cp.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("skill %s: copy input: %v: %s", spec.Label, err, tail(out))
	}

	// The hard timeout covers execution only.
	runCtx, cancelRun := context.WithTimeout(ctx, spec.Timeout)
	defer cancelRun()
	var stderr bytes.Buffer
	start := exec.CommandContext(runCtx, d.bin(), "start", "-a", name)
	start.Stdout = io.Discard
	start.Stderr = &limitedWriter{w: &stderr, n: 8 << 10}
	if err := start.Run(); err != nil {
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("%w: %s after %s", ErrTimeout, spec.Label, spec.Timeout)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("skill %s: exited with error: %v: %s", spec.Label, err, tail(stderr.Bytes()))
	}

	var out, cpErr bytes.Buffer
	get := exec.CommandContext(ctx, d.bin(), "cp", name+":"+outPath, "-")
	get.Stdout = &limitedWriter{w: &out, n: int(maxBytes) + 1<<20} // tar headers on top
	get.Stderr = &limitedWriter{w: &cpErr, n: 4 << 10}
	if err := get.Run(); err != nil {
		return nil, fmt.Errorf("skill %s: no %s: %v: %s", spec.Label, outPath, err, tail(cpErr.Bytes()))
	}
	return out.Bytes(), nil
}

// inputArchive builds the skill input: in/cell.json and in/<ref>.
func inputArchive(cell Cell, content []byte) ([]byte, error) {
	cellJSON, err := json.Marshal(cell)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"cell.json": cellJSON}
	if cell.Ref != "" {
		if err := ValidateRef(cell.Ref); err != nil {
			return nil, err
		}
		files[cell.Ref] = content
	}
	return archive(files)
}

// archive builds the tar copied to "/": in/ (root, read-only) holding files
// (keys relative to /in), and out/ (owned by the skill user).
func archive(files map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(files))
	for n := range files {
		if err := ValidateRef(n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	now := time.Now()
	dirs := map[string]bool{}
	addDir := func(name string, uid int, mode int64) error {
		if dirs[name] {
			return nil
		}
		dirs[name] = true
		return tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: mode, Uid: uid, Gid: uid, ModTime: now})
	}
	addFile := func(name string, data []byte) error {
		// Parent folders, root-owned and not writable.
		parts := strings.Split(path.Dir(name), "/")
		for i := range parts {
			if err := addDir(strings.Join(parts[:i+1], "/"), 0, 0o555); err != nil {
				return err
			}
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o444, Size: int64(len(data)), ModTime: now}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}
	if err := addDir("in", 0, 0o555); err != nil {
		return nil, err
	}
	for _, n := range names {
		if err := addFile("in/"+n, files[n]); err != nil {
			return nil, err
		}
	}
	if err := addDir("out", skillUID, 0o755); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ValidateRef rejects refs that could escape /in.
func ValidateRef(ref string) error {
	if strings.HasPrefix(ref, "/") || strings.Contains(ref, "\\") || path.Clean(ref) != ref || strings.HasPrefix(ref, "..") {
		return fmt.Errorf("skill: invalid ref %q", ref)
	}
	return nil
}

func firstFile(r io.Reader, limit int64) ([]byte, error) {
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("archive is empty")
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if h.Size > limit {
			return nil, fmt.Errorf("%s is %d bytes, limit %d", h.Name, h.Size, limit)
		}
		return io.ReadAll(io.LimitReader(tr, limit))
	}
}

// readDir reads every regular file of a `docker cp <dir>/. -` archive,
// keyed by path relative to that folder, up to limit bytes in total.
func readDir(r io.Reader, limit int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	var total int64
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		total += h.Size
		if total > limit {
			return nil, fmt.Errorf("container output exceeds %d bytes", limit)
		}
		// docker names entries after the copied folder: "out/x" (or "./x").
		name := strings.TrimPrefix(path.Clean(h.Name), "out/")
		b, err := io.ReadAll(io.LimitReader(tr, h.Size))
		if err != nil {
			return nil, err
		}
		out[name] = b
	}
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.n <= 0 {
		return len(p), nil // drop the excess, keep the process running
	}
	q := p
	if len(q) > l.n {
		q = q[:l.n]
	}
	n, err := l.w.Write(q)
	l.n -= n
	if err != nil {
		return n, err
	}
	return len(p), nil
}

func tail(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 500 {
		s = "…" + s[len(s)-500:]
	}
	return s
}

func randomID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
