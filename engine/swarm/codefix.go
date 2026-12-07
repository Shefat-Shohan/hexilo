package swarm

// Code fixes (Phase 6). A confirmed finding in a repository file becomes:
//
//	fix code:            the queen model writes the change and a new test;
//	                     the sandbox proves it: the test fails on the current
//	                     code and the whole suite passes with the change.
//	upgrade dependency:  npm moves the package to its fixed version (lockfile
//	                     only, no install scripts); the suite must still pass.
//
// On approval the change is committed to a new branch of the source repo
// (swarm/fix-<id>-...), the suite runs again on exactly that commit, and the
// finding's skill re-checks the changed file. The checked-out branch and
// working tree of the repo are never touched.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"hexilo/connectors/repo"
	"hexilo/engine/heal"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/store"
)

// Change is a code fix's record, stored as JSON with the fix.
type Change struct {
	Base     string            `json:"base"`           // commit the change applies to
	Files    map[string]string `json:"files"`          // changed or new files, full content
	Test     string            `json:"test,omitempty"` // path of the proof test (one of Files)
	Diff     string            `json:"diff"`           // against Base
	Proven   bool              `json:"proven"`         // the tests below prove it
	Baseline *TestRun          `json:"baseline,omitempty"`
	Before   *TestRun          `json:"before,omitempty"` // the proof test on the current code: must fail
	After    *TestRun          `json:"after,omitempty"`  // the whole suite with the change: must pass
	Branch   string            `json:"branch,omitempty"`
	Commit   string            `json:"commit,omitempty"`
	Applied  *TestRun          `json:"applied,omitempty"` // the suite on the branch's commit
	Attempts int               `json:"attempts,omitempty"`
	Note     string            `json:"note,omitempty"` // why it is not proven, or what to know
}

// TestRun is one run of the repo's tests in the sandbox.
type TestRun struct {
	Command string `json:"command"`
	Exit    int    `json:"exit"`
	Log     string `json:"log"` // the end of the output
	Ms      int64  `json:"ms"`
}

const (
	codeFixAttempts = 2
	testLogKeep     = 4 << 10
	repoCopyLimit   = 64 << 20
	maxFixFiles     = 6
	maxFixFileBytes = 256 << 10
)

// prepareRepoFix prepares a fix that changes the repository. Without a
// model, a sandbox or a test command it falls back to a written suggestion.
func (e *Engine) prepareRepoFix(ctx context.Context, m *mission.Mission, cell *store.Cell, f store.Finding, action string, budget queen.Budget) (heal.Proposal, *Change, error) {
	fallback := func(note string) (heal.Proposal, *Change, error) {
		hc := heal.Cell{Key: cell.Key, Type: cell.Type, Context: cell.Context}
		p, err := (*heal.Writer)(nil).Prepare(ctx, heal.ActManualFix, hc, healFinding(f), nil)
		if note != "" {
			p.Summary = strings.TrimSpace(p.Summary + "\n\n(" + note + ")")
		}
		return p, nil, err
	}
	base, _ := cell.Context["commit"].(string)
	src, err := e.repoDir(m)
	if err != nil || base == "" {
		return fallback("the repository is not available to prepare a change")
	}
	w, err := repo.Checkout(ctx, src, base, e.workDir())
	if err != nil {
		return heal.Proposal{}, nil, err
	}
	defer w.Close()
	switch action {
	case heal.ActUpgradeDependency:
		return e.dependencyFix(ctx, m, w, cell, f, base, fallback)
	default:
		if e.Writer == nil || e.Writer.Provider == nil {
			return fallback("no model is configured to write the change")
		}
		return e.codeFix(ctx, m, w, cell, f, base, budget, fallback)
	}
}

type fallbackFunc func(note string) (heal.Proposal, *Change, error)

// ---------- fix code ----------

type modelFix struct {
	Summary string `json:"summary"`
	Files   []struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"files"`
	Test struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	} `json:"test"`
}

func (e *Engine) codeFix(ctx context.Context, m *mission.Mission, w *repo.Worktree, cell *store.Cell, f store.Finding, base string, budget queen.Budget, fallback fallbackFunc) (heal.Proposal, *Change, error) {
	if m.Source.Test == "" {
		return fallback("the mission has no test command, so a change could not be proven")
	}
	orig, err := w.Files(repoCopyLimit)
	if err != nil {
		return fallback(err.Error())
	}
	if _, ok := orig[cell.Key]; !ok {
		return fallback("the file is not in the repository at commit " + short12(base))
	}
	ch := &Change{Base: base}
	// The suite must pass before anything else can prove something.
	baseline, err := e.runTests(ctx, m, orig)
	if err != nil {
		return heal.Proposal{}, nil, err
	}
	ch.Baseline = baseline
	if baseline.Exit != 0 {
		return fallback("the repository's tests already fail at commit " + short12(base) + ", so a fix cannot be proven")
	}

	prompt := codeFixPrompt(m, cell, f, orig)
	var feedback string
	var last *modelFix
	for attempt := 1; attempt <= codeFixAttempts; attempt++ {
		ch.Attempts = attempt
		fix, by, err := e.askFix(ctx, budget, prompt+feedback)
		if err != nil {
			return heal.Proposal{}, nil, err
		}
		if fix == nil {
			if last == nil {
				return fallback("the model could not write a change (budget reached or no answer)")
			}
			break
		}
		last = fix
		files, verr := checkModelFix(fix, orig)
		if verr != nil {
			feedback = "\n\nYour previous answer was rejected: " + verr.Error() + " Try again."
			continue
		}
		ch.Files, ch.Test = files, fix.Test.Path

		// 1. The new test alone against the current code: must fail.
		withTest := overlay(orig, map[string]string{fix.Test.Path: fix.Test.Content})
		if ch.Before, err = e.runTests(ctx, m, withTest); err != nil {
			return heal.Proposal{}, nil, err
		}
		// 2. The change and the test: the whole suite must pass.
		if ch.After, err = e.runTests(ctx, m, overlay(orig, files)); err != nil {
			return heal.Proposal{}, nil, err
		}
		switch {
		case ch.Before.Exit == 0:
			feedback = fmt.Sprintf("\n\nYour previous test (%s) PASSED on the current, unfixed code, so it does not prove the problem. "+
				"Write a test that fails now because of the problem and passes after the fix.", fix.Test.Path)
		case ch.After.Exit != 0:
			feedback = fmt.Sprintf("\n\nWith your previous change and test, the test suite FAILED (exit %d). The end of its output:\n%s\n"+
				"Fix the change or the test so the whole suite passes.", ch.After.Exit, tailText(ch.After.Log, 3000))
		default:
			ch.Proven = true
			return e.codeProposal(ctx, w, ch, fix.Summary, by)
		}
	}
	if last == nil || ch.Files == nil {
		return fallback("the model's change did not meet the rules for a fix")
	}
	ch.Note = "Not proven: after " + fmt.Sprint(ch.Attempts) + " attempts the test did not fail before the change and pass after it."
	p, ch, err := e.codeProposal(ctx, w, ch, last.Summary, "queen:"+e.Writer.Provider.Model(llm.RoleQueen))
	p.Apply = heal.ApplyManual // a suggestion only: a person applies it and asks for a re-check
	return p, ch, err
}

func (e *Engine) codeProposal(ctx context.Context, w *repo.Worktree, ch *Change, summary, by string) (heal.Proposal, *Change, error) {
	if err := w.Write(ch.Files); err != nil {
		return heal.Proposal{}, nil, err
	}
	diff, err := w.Diff(ctx)
	if err != nil {
		return heal.Proposal{}, nil, err
	}
	ch.Diff = diff
	if summary = strings.TrimSpace(summary); summary == "" {
		summary = "Change the code to remove the problem"
	}
	return heal.Proposal{Kind: heal.KindFix, Action: heal.ActFixCode, Apply: heal.ApplyBranch,
		Summary: summary, After: diff, By: by}, ch, nil
}

// askFix asks the queen model for a change. It returns nil (no error) when
// the budget is spent or the call fails.
func (e *Engine) askFix(ctx context.Context, budget queen.Budget, prompt string) (*modelFix, string, error) {
	p := e.Writer.Provider
	ok, err := budget.Allow(ctx)
	if err != nil || !ok {
		return nil, "", err
	}
	resp, callErr := p.Complete(ctx, llm.Request{Role: llm.RoleQueen, System: codeFixSystem, Prompt: prompt, Schema: codeFixSchema, MaxTokens: 24000})
	call := queen.Call{Model: p.Model(llm.RoleQueen), Err: callErr}
	if resp != nil {
		call.Model, call.Usage, call.Duration = resp.Model, resp.Usage, resp.Duration.Milliseconds()
	}
	if err := budget.Record(ctx, call); err != nil {
		return nil, "", err
	}
	if callErr != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		slog.Warn("code fix: model call failed", "err", callErr)
		return nil, "", nil
	}
	var fix modelFix
	if err := json.Unmarshal([]byte(resp.Text), &fix); err != nil {
		return nil, "", nil
	}
	return &fix, "queen:" + call.Model, nil
}

// checkModelFix enforces the rules for a change: safe paths, a few files,
// one new test file, and no edits to existing tests or lockfiles.
func checkModelFix(fix *modelFix, orig map[string][]byte) (map[string]string, error) {
	if len(fix.Files) == 0 || len(fix.Files) > maxFixFiles {
		return nil, fmt.Errorf("change between 1 and %d files.", maxFixFiles)
	}
	tp := fix.Test.Path
	if err := repo.SafePath(tp); err != nil || strings.TrimSpace(fix.Test.Content) == "" {
		return nil, errors.New("give the test a new relative path and content.")
	}
	if _, exists := orig[tp]; exists {
		return nil, fmt.Errorf("the test must be a NEW file; %s already exists.", tp)
	}
	out := map[string]string{tp: fix.Test.Content}
	for _, f := range fix.Files {
		if err := repo.SafePath(f.Path); err != nil {
			return nil, fmt.Errorf("%q is not a safe relative path.", f.Path)
		}
		if f.Path == tp {
			return nil, errors.New("the test file must not also be in files.")
		}
		if isTestPath(f.Path) {
			return nil, fmt.Errorf("do not change existing tests (%s); fix the code.", f.Path)
		}
		if repoLockfile(f.Path) {
			return nil, fmt.Errorf("do not edit %s.", f.Path)
		}
		if len(f.Content) > maxFixFileBytes {
			return nil, fmt.Errorf("%s is too large.", f.Path)
		}
		if o, ok := orig[f.Path]; ok && string(o) == f.Content {
			continue // unchanged
		}
		out[f.Path] = f.Content
	}
	if len(out) == 1 {
		return nil, errors.New("the change must modify at least one file besides the test.")
	}
	return out, nil
}

var testPathRe = regexp.MustCompile(`(^|/)(test|tests|__tests__|spec)/|[._-](test|spec)\.[a-z]+$|_test\.(go|py)$|(^|/)test_[^/]+\.py$`)

func isTestPath(p string) bool { return testPathRe.MatchString(p) }

func repoLockfile(p string) bool {
	switch path.Base(p) {
	case "package-lock.json", "yarn.lock", "pnpm-lock.yaml", "go.sum", "poetry.lock", "Pipfile.lock", "Gemfile.lock", "composer.lock", "Cargo.lock":
		return true
	}
	return false
}

func overlay(orig map[string][]byte, files map[string]string) map[string][]byte {
	out := make(map[string][]byte, len(orig)+len(files))
	for k, v := range orig {
		out[k] = v
	}
	for k, v := range files {
		out[k] = []byte(v)
	}
	return out
}

func (e *Engine) runTests(ctx context.Context, m *mission.Mission, files map[string][]byte) (*TestRun, error) {
	res, err := e.Sandbox.Run(ctx, SandboxJob{Label: "tests", Image: m.Source.TestImage, Script: m.Source.Test, Files: files})
	if err != nil {
		return nil, fmt.Errorf("test sandbox: %w", err)
	}
	return &TestRun{Command: m.Source.Test, Exit: res.Exit, Log: tailText(res.Log, testLogKeep), Ms: res.Duration.Milliseconds()}, nil
}

// codeFixPrompt gives the model the file, the finding, files it imports,
// an existing test to copy the style of, and the repo's layout.
func codeFixPrompt(m *mission.Mission, cell *store.Cell, f store.Finding, orig map[string][]byte) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Problem: %s\n", f.Title)
	if len(f.Evidence) > 0 {
		fmt.Fprintf(&b, "Evidence:\n- %s\n", strings.Join(f.Evidence, "\n- "))
	}
	if f.SuggestedFix != "" {
		fmt.Fprintf(&b, "Suggested fix: %s\n", f.SuggestedFix)
	}
	fmt.Fprintf(&b, "Test command (runs offline from the repository root): %s\n\n", m.Source.Test)

	var paths []string
	for p := range orig {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	if len(paths) > 300 {
		paths = paths[:300]
	}
	fmt.Fprintf(&b, "Files in the repository:\n%s\n\n", strings.Join(paths, "\n"))

	content := string(orig[cell.Key])
	example := ""
	for _, p := range paths {
		if isTestPath(p) && len(orig[p]) < 16<<10 {
			example = p
			break
		}
	}
	fmt.Fprintf(&b, "=== %s (the file with the problem) ===\n%s\n", cell.Key, clipText(content, 60<<10))
	// Files the problem file or the example test import (e.g. the schema).
	refs := content
	if example != "" {
		refs += string(orig[example])
	}
	shown := 0
	for _, p := range paths {
		if p == cell.Key || shown >= 4 || isTestPath(p) || len(orig[p]) >= 20<<10 {
			continue
		}
		name := strings.TrimSuffix(path.Base(p), path.Ext(p))
		if name != "" && (strings.Contains(refs, "/"+name+"\"") || strings.Contains(refs, "/"+name+"'") ||
			strings.Contains(refs, "/"+name+".")) {
			fmt.Fprintf(&b, "\n=== %s (used by the file or its tests) ===\n%s\n", p, orig[p])
			shown++
		}
	}
	for _, name := range []string{"package.json", "pyproject.toml", "go.mod"} {
		if c, ok := orig[name]; ok && len(c) < 8<<10 {
			fmt.Fprintf(&b, "\n=== %s ===\n%s\n", name, c)
		}
	}
	if example != "" {
		fmt.Fprintf(&b, "\n=== %s (an existing test: copy its style and setup) ===\n%s\n", example, orig[example])
	}
	return b.String()
}

const codeFixSystem = `You fix one security problem in a code repository and prove the fix with a test.

Return:
- "files": the complete new content of every file you change (usually one). Make the smallest change that removes the problem. Keep the code's style, names and behaviour for legitimate use. Do not add dependencies.
- "test": ONE new test file, at a new path next to the existing tests, written with the repository's own test framework and setup. It must FAIL on the current code because of the problem and PASS after your change. It must test behaviour (another user's request is refused; an injection payload does not leak other rows; the secret comes from the environment), never the source text. Tests run offline with no new packages.
- "summary": one or two plain sentences on what the change does, for the person approving it.

For a secret written in the code: read it from an environment variable instead. Keep the app usable in tests and development (for example a random value per process when the variable is missing, outside production), and do not print the secret.
Never weaken other checks, delete tests or skip them.`

var codeFixSchema = map[string]any{
	"type":                 "object",
	"additionalProperties": false,
	"required":             []string{"summary", "files", "test"},
	"properties": map[string]any{
		"summary": map[string]any{"type": "string"},
		"files": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object", "additionalProperties": false, "required": []string{"path", "content"},
				"properties": map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}},
			},
		},
		"test": map[string]any{
			"type": "object", "additionalProperties": false, "required": []string{"path", "content"},
			"properties": map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}},
		},
	},
}

// ---------- upgrade dependency ----------

var (
	pkgLineRe   = regexp.MustCompile(`^package: (\S+) (\S+) \((\w+)\) in (\S+)$`)
	fixedLineRe = regexp.MustCompile(`^fixed in: (\S+)$`)
	versionRe   = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,64}$`)
	npmNameRe   = regexp.MustCompile(`^(@[a-z0-9._~-]+/)?[a-z0-9._~-]{1,214}$`)
)

func (e *Engine) dependencyFix(ctx context.Context, m *mission.Mission, w *repo.Worktree, cell *store.Cell, f store.Finding, base string, fallback fallbackFunc) (heal.Proposal, *Change, error) {
	var name, from, eco, fixed string
	for _, ev := range f.Evidence {
		if g := pkgLineRe.FindStringSubmatch(ev); g != nil {
			name, from, eco = g[1], g[2], g[3]
		}
		if g := fixedLineRe.FindStringSubmatch(ev); g != nil {
			fixed = g[1]
		}
	}
	switch {
	case fixed == "" || name == "":
		return fallback("no fixed version is known")
	case eco != "npm" || path.Base(cell.Key) != "package-lock.json":
		return fallback("automatic upgrades are supported for npm lockfiles so far")
	case !npmNameRe.MatchString(name) || !versionRe.MatchString(fixed):
		return fallback("unexpected package name or version")
	case m.Source.Test == "":
		return fallback("the mission has no test command, so the upgrade could not be proven")
	}
	dir := path.Dir(cell.Key)
	pj := path.Join(dir, "package.json")
	orig, err := w.Files(repoCopyLimit)
	if err != nil {
		return fallback(err.Error())
	}
	var manifest map[string]any
	if err := json.Unmarshal(orig[pj], &manifest); err != nil {
		return fallback(pj + " could not be read")
	}
	spec := ""
	for _, sec := range []string{"dependencies", "devDependencies", "optionalDependencies"} {
		if deps, ok := manifest[sec].(map[string]any); ok {
			if s, ok := deps[name].(string); ok {
				spec = s
			}
		}
	}
	if spec == "" {
		return fallback(name + " is not a direct dependency; upgrade the package that brings it in, or add an npm \"overrides\" entry")
	}
	flags := "--save-exact"
	target := name + "@" + fixed
	if strings.HasPrefix(spec, "^") || strings.HasPrefix(spec, "~") {
		flags, target = "", name+"@"+spec[:1]+fixed
	}
	script := "cd " + shellQuote(dir) + " && npm install " + shellQuote(target) + " " + flags +
		" --package-lock-only --ignore-scripts --no-audit --no-fund"
	res, err := e.Sandbox.Run(ctx, SandboxJob{Label: "npm", Image: m.Source.TestImage, Script: script, Files: orig,
		Network: true, Collect: []string{pj, cell.Key}})
	if err != nil {
		return heal.Proposal{}, nil, fmt.Errorf("dependency sandbox: %w", err)
	}
	if res.Exit != 0 || res.Files[cell.Key] == "" {
		return fallback("npm could not update the lockfile: " + tailText(res.Log, 400))
	}
	files := map[string]string{}
	for _, p := range []string{pj, cell.Key} {
		if res.Files[p] != "" && res.Files[p] != string(orig[p]) {
			files[p] = res.Files[p]
		}
	}
	ch := &Change{Base: base, Files: files}
	if ch.After, err = e.runTests(ctx, m, overlay(orig, files)); err != nil {
		return heal.Proposal{}, nil, err
	}
	ch.Proven = ch.After.Exit == 0
	summary := fmt.Sprintf("Upgrade %s from %s to %s, the first version without the known vulnerabilities. Lockfile only: no install scripts were run.", name, from, fixed)
	if !ch.Proven {
		ch.Note = "Not proven: the tests fail with the upgrade."
	}
	p, ch, err := e.codeProposal(ctx, w, ch, summary, "rules")
	p.Action = heal.ActUpgradeDependency
	if !ch.Proven {
		p.Apply = heal.ApplyManual
	}
	return p, ch, err
}

// ---------- apply ----------

// applyBranch commits an approved code fix to a new branch of the source
// repo, after running the suite on exactly that change, and points the cell
// at the changed file so the re-check sees it.
func (e *Engine) applyBranch(ctx context.Context, m *mission.Mission, f *store.Fix, cell *store.Cell) error {
	var ch Change
	if err := json.Unmarshal(f.Change, &ch); err != nil || len(ch.Files) == 0 {
		return errors.New("the fix has no recorded change")
	}
	src, err := e.repoDir(m)
	if err != nil {
		return err
	}
	w, err := repo.Checkout(ctx, src, ch.Base, e.workDir())
	if err != nil {
		return err
	}
	defer w.Close()
	if err := w.Write(ch.Files); err != nil {
		return err
	}
	files, err := w.Files(repoCopyLimit)
	if err != nil {
		return err
	}
	if m.Source.Test != "" {
		if ch.Applied, err = e.runTests(ctx, m, files); err != nil {
			return err
		}
		if ch.Applied.Exit != 0 {
			_ = e.Store.SetFixChange(ctx, f.ID, ch)
			return fmt.Errorf("the tests fail on the fix branch (exit %d); nothing was pushed", ch.Applied.Exit)
		}
	}
	finding, err := e.Store.GetFinding(ctx, f.FindingID)
	if err != nil {
		return err
	}
	branch := fmt.Sprintf("swarm/fix-%d-%s", f.ID, slug(finding.Title))
	msg := fmt.Sprintf("Fix: %s\n\n%s\n\nFound by %s in %s.", finding.Title, f.Summary, finding.Skill, cell.Key)
	if ch.Test != "" {
		msg += fmt.Sprintf("\nProof: %s fails before this change and passes after it.", ch.Test)
	}
	msg += fmt.Sprintf("\nPrepared by Swarm (run %d, fix %d).", f.RunID, f.ID)
	if ch.Commit, err = w.CommitAndPush(ctx, branch, msg); err != nil {
		return err
	}
	ch.Branch = branch
	if err := e.Store.SetFixChange(ctx, f.ID, ch); err != nil {
		return err
	}
	if _, err := e.Store.MarkApplied(ctx, f.ID, cell.Ref, "branch:"+branch); err != nil {
		return err
	}
	if content, ok := ch.Files[cell.Key]; ok {
		if err := e.pointCellAt(ctx, cell, []byte(content), fmt.Sprintf("fix%d", f.ID)); err != nil {
			return err
		}
	}
	e.Store.Log(ctx, f.RunID, "info", fmt.Sprintf("Branch %s created in %s (commit %s); re-checking %s",
		branch, m.Source.Path, short12(ch.Commit), shortKey(cell.Key)))
	return nil
}

// refreshFile reads a file cell again from the repository's working tree,
// after a person applied a change there themselves.
func (e *Engine) refreshFile(ctx context.Context, m *mission.Mission, cell *store.Cell, fixID int64) error {
	src, err := e.repoDir(m)
	if err != nil {
		return err
	}
	if err := repo.SafePath(cell.Key); err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(cell.Key)))
	if err != nil {
		return fmt.Errorf("could not read %s from the repository: %w", cell.Key, err)
	}
	return e.pointCellAt(ctx, cell, b, fmt.Sprintf("check%d", fixID))
}

func (e *Engine) pointCellAt(ctx context.Context, cell *store.Cell, content []byte, suffix string) error {
	ref := fileRef(cell.RunID, cell.Key) + "." + suffix
	if err := e.Files.Put(ctx, ref, bytes.NewReader(content)); err != nil {
		return err
	}
	if err := e.Store.SetCellContent(ctx, cell.ID, ref, map[string]any{}); err != nil {
		return err
	}
	cell.Ref = ref
	return nil
}

// ---------- helpers ----------

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	if s == "" {
		s = "change"
	}
	return s
}

func short12(s string) string {
	if len(s) > 12 {
		return s[:12]
	}
	return s
}

func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "\n… (cut)"
}
