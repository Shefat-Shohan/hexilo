package skill

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

// Long-running skill workers (plan v0.6 section 4.3): a container skill is
// started once and serves many cells, instead of one container per cell.
//
// The worker is the skill's own image and command, started with
// SWARM_SKILL_WORKER=1 under the same sandbox as before (non-root, no
// capabilities, limits, no network unless declared). It speaks JSON lines:
//
//	stdin   {"id": 1, "cell": {...}, "content": "<base64>"}     one request at a time
//	stdout  @swarm {"id": 1, "findings": [...]}                  or {"id": 1, "error": "..."}
//
// Only stdout lines that start with "@swarm " are responses; anything else a
// tool prints is logged and ignored. The worker exits when stdin closes.
//
// A worker belongs to one Session (one bee in one run), so it only ever sees
// the cells of that run (plan v0.6 section 12, customer isolation).

// WorkerEnv is set in a worker container; a skill that sees it serves requests.
const WorkerEnv = "SWARM_SKILL_WORKER"

// workerPrefix marks response lines on the worker's stdout.
const workerPrefix = "@swarm "

// workerMaxCells recycles a worker after this many cells, so a slow leak in
// a tool (a browser, a scanner) cannot build up over a long run.
const workerMaxCells = 200

type workerRequest struct {
	ID      int64  `json:"id"`
	Cell    Cell   `json:"cell"`
	Content []byte `json:"content"`
}

type workerResponse struct {
	ID       int64     `json:"id"`
	Findings []Finding `json:"findings"`
	Error    string    `json:"error"`
}

type worker struct {
	skill  string
	name   string // container name
	bin    string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	resp   chan workerResponse
	done   chan struct{} // closed when the reader stops (worker exited)
	stderr *ringBuffer
	nextID int64
	served int
}

// startWorker starts a worker container for s. It lives until stop is
// called, independent of ctx (which only bounds the start).
func (d *DockerRunner) startWorker(ctx context.Context, s *Skill) (*worker, error) {
	if err := d.EnsureImage(ctx, s); err != nil {
		return nil, err
	}
	name := "swarm-worker-" + s.Name + "-" + randomID()
	args := append([]string{"run", "-i", "--rm", "--name", name, "--log-driver", "none",
		"--env", WorkerEnv + "=1", "--label", "swarm.worker=1"},
		sandboxArgs(ContainerSpec{Label: s.Name, Network: s.Network, Memory: s.Memory, CPUs: s.CPUs, PIDs: s.PIDs})...)
	args = append(args, s.Image)
	args = append(args, s.Command...)

	cmd := exec.Command(d.bin(), args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	w := &worker{skill: s.Name, name: name, bin: d.bin(), cmd: cmd, stdin: stdin,
		resp: make(chan workerResponse, 1), done: make(chan struct{}), stderr: &ringBuffer{max: 8 << 10}}
	cmd.Stderr = w.stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("skill %s: start worker: %w", s.Name, err)
	}
	go w.read(stdout)
	go func() { _ = cmd.Wait() }()
	slog.Debug("skill worker started", "skill", s.Name, "container", name)
	return w, nil
}

// read turns response lines into responses until the worker exits.
func (w *worker) read(r io.Reader) {
	defer close(w.done)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), maxOutputBytes+64<<10)
	for sc.Scan() {
		line := sc.Bytes()
		if !bytes.HasPrefix(line, []byte(workerPrefix)) {
			slog.Debug("skill worker output", "skill", w.skill, "line", tail(line))
			continue
		}
		var resp workerResponse
		if err := json.Unmarshal(line[len(workerPrefix):], &resp); err != nil {
			resp = workerResponse{ID: -1, Error: "response is not valid JSON: " + err.Error()}
		}
		w.resp <- resp
	}
	if err := sc.Err(); err != nil {
		w.resp <- workerResponse{ID: -1, Error: "reading worker output: " + err.Error()}
	}
}

// do sends one cell and waits for its findings, at most timeout. usable is
// false when the worker must not take another cell (it timed out, exited,
// broke the protocol, or was left mid-cell); the caller then stops it.
func (w *worker) do(ctx context.Context, timeout time.Duration, cell Cell, content []byte) (out []Finding, usable bool, err error) {
	w.nextID++
	id := w.nextID
	line, err := json.Marshal(workerRequest{ID: id, Cell: cell, Content: content})
	if err != nil {
		return nil, true, err
	}
	line = append(line, '\n')

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	wrote := make(chan error, 1)
	go func() { _, err := w.stdin.Write(line); wrote <- err }()

	for {
		select {
		case err := <-wrote:
			if err != nil {
				return nil, false, w.broken("send cell: " + err.Error())
			}
			wrote = nil
		case resp := <-w.resp:
			if resp.ID != id {
				return nil, false, w.broken(fmt.Sprintf("answer for request %d while waiting for %d: %s", resp.ID, id, resp.Error))
			}
			w.served++
			if resp.Error != "" {
				// The skill failed on this cell but answered: the worker is fine.
				return nil, true, fmt.Errorf("skill %s: %s", w.skill, resp.Error)
			}
			return resp.Findings, true, nil
		case <-w.done:
			return nil, false, w.broken("worker exited")
		case <-timer.C:
			return nil, false, fmt.Errorf("%w: %s after %s", ErrTimeout, w.skill, timeout)
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}

func (w *worker) broken(msg string) error {
	return fmt.Errorf("skill %s: %s: %s", w.skill, msg, tail(w.stderr.Bytes()))
}

// alive reports whether the worker can take another cell.
func (w *worker) alive() bool {
	select {
	case <-w.done:
		return false
	default:
		return w.served < workerMaxCells
	}
}

// stop closes stdin so the worker exits on its own, and removes the
// container if it does not.
func (w *worker) stop() {
	_ = w.stdin.Close()
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, w.bin, "rm", "-f", w.name).Run()
	if w.cmd.Process != nil {
		_ = w.cmd.Process.Kill()
	}
	slog.Debug("skill worker stopped", "skill", w.skill, "container", w.name, "served", w.served)
}

// sandboxArgs are the docker flags every skill container gets.
func sandboxArgs(spec ContainerSpec) []string {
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
	args := []string{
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
	return args
}

// ringBuffer keeps the last max bytes written to it.
type ringBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.b = append(r.b, p...)
	if len(r.b) > r.max {
		r.b = append([]byte(nil), r.b[len(r.b)-r.max:]...)
	}
	return len(p), nil
}

func (r *ringBuffer) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]byte(nil), r.b...)
}

// Session runs skills for one bee in one run. Container skills keep one
// worker each, started on first use and reused for every cell the bee
// claims; Close stops them. A Session is not safe for concurrent use.
type Session struct {
	e       *Executor
	workers map[string]*worker
}

// NewSession starts a session. Close it when the bee is done.
func (e *Executor) NewSession() *Session {
	return &Session{e: e, workers: map[string]*worker{}}
}

// Close stops the session's workers.
func (s *Session) Close() {
	var wg sync.WaitGroup
	for name, w := range s.workers {
		wg.Add(1)
		go func() { defer wg.Done(); w.stop() }()
		delete(s.workers, name)
	}
	wg.Wait()
}

// runContainer runs a container skill on the session's worker for it,
// starting or replacing the worker as needed.
func (s *Session) runContainer(ctx context.Context, sk *Skill, cell Cell, content []byte) ([]Finding, error) {
	d := s.e.Docker
	if cell.Ref != "" {
		if err := ValidateRef(cell.Ref); err != nil {
			return nil, err
		}
	}
	w := s.workers[sk.Name]
	if w != nil && !w.alive() {
		w.stop()
		w, s.workers[sk.Name] = nil, nil
	}
	timeout := sk.Timeout
	if w == nil {
		// Building a missing image must not count against the timeout.
		if err := d.EnsureImage(ctx, sk); err != nil {
			return nil, err
		}
		var err error
		if w, err = d.startWorker(ctx, sk); err != nil {
			return nil, err
		}
		s.workers[sk.Name] = w
		timeout += containerOverhead // the first cell also waits for the worker to start
	}
	out, usable, err := w.do(ctx, timeout, cell, content)
	if !usable {
		// A timed-out or broken worker may still be busy: start fresh next time.
		w.stop()
		delete(s.workers, sk.Name)
	}
	return out, err
}
