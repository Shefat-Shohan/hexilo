// Package skill defines the bee skill contract and runs skills.
//
// Every skill, whatever language it is written in, takes one cell and returns
// zero or more findings:
//
//	input:  {"cell_id": "c_123", "type": "page", "ref": "pages/run_42/c_123.html", "context": {...}}
//	output: [{"skill": "...", "severity": "medium", "title": "...", "evidence": [...],
//	          "suggested_fix": "...", "confidence": 0.97}]
//
// Skills run in-process (builtin: fast deterministic rules), on the bee model
// (role cards), or in a container as a long-running worker that serves many
// cells of one run (worker.go: hard timeout per cell, no network unless
// declared).
package skill

import (
	"context"
	"errors"
	"fmt"
	"os"
	pathpkg "path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Cell is the skill contract input.
type Cell struct {
	CellID  string         `json:"cell_id"`
	Type    string         `json:"type"`
	Ref     string         `json:"ref"`
	Context map[string]any `json:"context"`
}

// Finding is the skill contract output.
type Finding struct {
	Skill        string   `json:"skill" yaml:"skill"`
	Severity     string   `json:"severity" yaml:"severity"`
	Title        string   `json:"title" yaml:"title"`
	Evidence     []string `json:"evidence" yaml:"evidence"`
	SuggestedFix string   `json:"suggested_fix" yaml:"suggested_fix"`
	Confidence   float64  `json:"confidence" yaml:"confidence"`
}

// Severities in increasing order.
var Severities = []string{"info", "low", "medium", "high", "critical"}

// Runner kinds.
const (
	RunnerBuiltin   = "builtin"
	RunnerContainer = "container"
	RunnerModel     = "model" // a role card run by the bee model (see RoleCard)
)

// RoleCard is a model bee's fixed job description: one job, what to report,
// what not to, and a few examples. The bee model gets it together with the
// queen's broadcast and one cell.
type RoleCard struct {
	Job      string    `yaml:"job" json:"job"`
	Report   []string  `yaml:"report" json:"report"`
	Ignore   []string  `yaml:"ignore" json:"ignore,omitempty"`
	Examples []Example `yaml:"examples" json:"examples,omitempty"`
}

// Example is one worked example on a role card.
type Example struct {
	Input    string    `yaml:"input" json:"input"`
	Findings []Finding `yaml:"findings" json:"findings"` // empty: nothing to report
}

// ModelRunner runs model skills (role cards). Set by the engine; nil
// disables them.
type ModelRunner func(ctx context.Context, s *Skill, cell Cell, content []byte) ([]Finding, error)

// BuiltinFunc is an in-process skill.
type BuiltinFunc func(ctx context.Context, cell Cell, content []byte) ([]Finding, error)

// Skill describes one check.
type Skill struct {
	Name        string   `yaml:"name"`
	Description string   `yaml:"description"`
	Runner      string   `yaml:"runner"`
	CellTypes   []string `yaml:"cell_types"` // empty = any
	// Paths limits a skill to cells whose context "path" matches one of these
	// globs ("*.js" matches the file name; "src/*.js" the whole path). Cells
	// without a path, and skills without paths, always match.
	Paths   []string      `yaml:"paths"`
	Timeout time.Duration `yaml:"timeout"`

	// Container skills only.
	Image    string   `yaml:"image"`
	Build    string   `yaml:"build"`   // Dockerfile folder, relative to the manifest; built if the image is missing
	Network  bool     `yaml:"network"` // false = --network none
	Memory   string   `yaml:"memory"`  // e.g. "256m"
	CPUs     string   `yaml:"cpus"`    // e.g. "1"
	PIDs     int      `yaml:"pids"`    // process limit (default 128; browsers need more)
	Command  []string `yaml:"command"` // arguments after the image (several skills can share one image)
	buildDir string

	// Model skills only.
	RoleCard *RoleCard `yaml:"role_card"`
	MaxBytes int       `yaml:"max_bytes"` // cell content sent to the model (default 20000)
	// UsesModel marks a builtin skill that asks a model (e.g. access-control).
	UsesModel bool `yaml:"-"`

	fn BuiltinFunc
}

// Brain is the kind of brain a skill uses: "rule" (a tool, no AI) or
// "bee" (the cheap model). Escalations go one step up: rule -> bee -> queen.
func (s *Skill) Brain() string {
	if s.Runner == RunnerModel || s.UsesModel {
		return "bee"
	}
	return "rule"
}

// Supports reports whether the skill accepts a cell type.
func (s *Skill) Supports(cellType string) bool {
	if len(s.CellTypes) == 0 {
		return true
	}
	for _, t := range s.CellTypes {
		if t == cellType {
			return true
		}
	}
	return false
}

// Lists reports whether the skill names cellType explicitly (a skill with
// no cell types accepts any, but lists none).
func (s *Skill) Lists(cellType string) bool {
	for _, t := range s.CellTypes {
		if t == cellType {
			return true
		}
	}
	return false
}

// MatchesPath reports whether the skill should run on a cell (see Paths).
func (s *Skill) MatchesPath(cell Cell) bool {
	p, _ := cell.Context["path"].(string)
	if len(s.Paths) == 0 || p == "" {
		return true
	}
	base := pathpkg.Base(p)
	for _, g := range s.Paths {
		target := base
		if strings.Contains(g, "/") {
			target = p
		}
		if ok, _ := pathpkg.Match(g, target); ok {
			return true
		}
	}
	return false
}

// Registry holds all known skills by name.
type Registry struct {
	skills map[string]*Skill
}

// NewRegistry returns a registry with the builtin skills registered.
func NewRegistry() *Registry {
	r := &Registry{skills: map[string]*Skill{}}
	for _, s := range append(append(append(append(builtins(), webBuiltins()...), pageBuiltins()...), siteBuiltins()...), phase2Builtins()...) {
		r.skills[s.Name] = s
	}
	return r
}

// RegisterBuiltin adds an in-process skill (used by tests and future rule packs).
func (r *Registry) RegisterBuiltin(name string, cellTypes []string, fn BuiltinFunc) {
	r.skills[name] = &Skill{Name: name, Runner: RunnerBuiltin, CellTypes: cellTypes, Timeout: 10 * time.Second, fn: fn}
}

// RegisterBuiltinSkill adds an in-process skill described by s (name, cell
// types, paths, timeout; default timeout 3 minutes, for model calls).
func (r *Registry) RegisterBuiltinSkill(s *Skill, fn BuiltinFunc) {
	c := *s
	c.Runner, c.fn = RunnerBuiltin, fn
	if c.Timeout <= 0 {
		c.Timeout = 3 * time.Minute
	}
	r.skills[c.Name] = &c
}

// Get returns a skill by name.
func (r *Registry) Get(name string) (*Skill, bool) {
	s, ok := r.skills[name]
	return s, ok
}

// SkillSupports implements mission.SkillLookup.
func (r *Registry) SkillSupports(name, cellType string) (exists, supports bool) {
	s, ok := r.skills[name]
	if !ok {
		return false, false
	}
	return true, s.Supports(cellType)
}

// Names returns all skill names, sorted.
func (r *Registry) Names() []string {
	names := make([]string, 0, len(r.skills))
	for n := range r.skills {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// LoadManifests reads <dir>/*/skill.yaml for container skills.
// A missing dir is not an error.
func (r *Registry) LoadManifests(dir string) error { return r.LoadManifestsOf(dir) }

// LoadManifestsOf loads only the skills whose runner is one of runners (all
// of them when none is given): model skills load without Docker.
func (r *Registry) LoadManifestsOf(dir string, runners ...string) error {
	paths, err := filepath.Glob(filepath.Join(dir, "*", "skill.yaml"))
	if err != nil {
		return err
	}
	var errs []error
	for _, p := range paths {
		s, err := loadManifest(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if len(runners) > 0 && !slices.Contains(runners, s.Runner) {
			continue
		}
		if _, dup := r.skills[s.Name]; dup {
			errs = append(errs, fmt.Errorf("%s: skill %q already registered", p, s.Name))
			continue
		}
		r.skills[s.Name] = s
	}
	return errors.Join(errs...)
}

func loadManifest(path string) (*Skill, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s Skill
	dec := yaml.NewDecoder(strings.NewReader(string(b)))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	switch {
	case !validName(s.Name):
		return nil, fmt.Errorf("%s: name must match [a-z0-9-]+", path)
	case s.Runner == RunnerModel:
		if s.RoleCard == nil || strings.TrimSpace(s.RoleCard.Job) == "" || len(s.RoleCard.Report) == 0 {
			return nil, fmt.Errorf("%s: a model skill needs role_card.job and role_card.report", path)
		}
		if s.Image != "" || s.Build != "" || len(s.Command) > 0 {
			return nil, fmt.Errorf("%s: a model skill has no image, build or command", path)
		}
		if s.Timeout <= 0 {
			s.Timeout = 2 * time.Minute
		}
		if s.MaxBytes <= 0 {
			s.MaxBytes = 20000
		}
		return &s, nil
	case s.Runner != RunnerContainer:
		return nil, fmt.Errorf("%s: runner must be %q or %q (builtin skills are registered in code)", path, RunnerContainer, RunnerModel)
	case s.Image == "":
		return nil, fmt.Errorf("%s: image is required", path)
	}
	if s.Timeout <= 0 {
		s.Timeout = 30 * time.Second
	}
	if s.Timeout > 10*time.Minute {
		return nil, fmt.Errorf("%s: timeout above 10m", path)
	}
	if s.Memory == "" {
		s.Memory = "256m"
	}
	if s.CPUs == "" {
		s.CPUs = "1"
	}
	if s.PIDs == 0 {
		s.PIDs = 128
	}
	if s.PIDs < 16 || s.PIDs > 4096 {
		return nil, fmt.Errorf("%s: pids must be between 16 and 4096", path)
	}
	for _, g := range s.Paths {
		if _, err := pathpkg.Match(g, ""); err != nil {
			return nil, fmt.Errorf("%s: bad paths glob %q", path, g)
		}
	}
	if s.Build != "" {
		s.buildDir = filepath.Join(filepath.Dir(path), s.Build)
	}
	return &s, nil
}

func validName(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// Output limits keep a misbehaving skill from flooding the database.
const (
	maxFindings      = 200
	maxTitleLen      = 300
	maxEvidenceItems = 50
	maxEvidenceLen   = 1000
	maxFixLen        = 2000
)

// Normalize validates skill output and stamps the skill name (a skill cannot
// report findings under another skill's name). Over-long text is truncated.
func Normalize(skillName string, in []Finding) ([]Finding, error) {
	if len(in) > maxFindings {
		return nil, fmt.Errorf("skill %s: %d findings exceeds limit of %d", skillName, len(in), maxFindings)
	}
	out := make([]Finding, 0, len(in))
	for i, f := range in {
		f.Skill = skillName
		f.Title = strings.TrimSpace(f.Title)
		if f.Title == "" {
			return nil, fmt.Errorf("skill %s: finding %d has no title", skillName, i)
		}
		if !validSeverity(f.Severity) {
			return nil, fmt.Errorf("skill %s: finding %d has invalid severity %q", skillName, i, f.Severity)
		}
		if f.Confidence < 0 || f.Confidence > 1 {
			return nil, fmt.Errorf("skill %s: finding %d confidence %v outside 0..1", skillName, i, f.Confidence)
		}
		f.Title = truncate(f.Title, maxTitleLen)
		f.SuggestedFix = truncate(f.SuggestedFix, maxFixLen)
		if len(f.Evidence) > maxEvidenceItems {
			f.Evidence = f.Evidence[:maxEvidenceItems]
		}
		for j := range f.Evidence {
			f.Evidence[j] = truncate(f.Evidence[j], maxEvidenceLen)
		}
		if f.Evidence == nil {
			f.Evidence = []string{}
		}
		out = append(out, f)
	}
	return out, nil
}

func validSeverity(s string) bool {
	for _, v := range Severities {
		if s == v {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s + "…"
}
