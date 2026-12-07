// Package mission loads mission definitions (YAML) and validates them
// against schema.json, then against the skill registry.
package mission

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"
)

//go:embed schema.json
var schemaJSON []byte

// Defaults applied when a mission leaves a field out.
const (
	DefaultBees          = 8
	DefaultMinConfidence = 0.5
	DefaultVerifyMode    = "queen"
)

// Mission is a validated mission definition.
type Mission struct {
	Name        string   `json:"mission"`
	Description string   `json:"description,omitempty"`
	Source      Source   `json:"source"`
	Cell        string   `json:"cell"`
	Priority    string   `json:"priority,omitempty"`
	Skills      []string `json:"skills"`
	Bees        int      `json:"bees"`
	Budget      Budget   `json:"budget"`
	Verify      Verify   `json:"verify"`
	Heal        *Heal    `json:"heal,omitempty"`
	Policy      *Policy  `json:"policy,omitempty"`

	// Checksum of the source file, to detect changes.
	Checksum string `json:"-"`
	File     string `json:"-"`
}

type Source struct {
	Type  string       `json:"type"`
	Cells []SourceCell `json:"cells,omitempty"`

	// Website source.
	URL           string  `json:"url,omitempty"`
	MaxPages      int     `json:"max_pages,omitempty"`
	MaxDepth      int     `json:"max_depth,omitempty"`
	RatePerSecond float64 `json:"rate_per_second,omitempty"`
	CheckExternal *bool   `json:"check_external,omitempty"`
	MaxLinkChecks int     `json:"max_link_checks,omitempty"`
	Render        string  `json:"render,omitempty"` // auto (default) | always | never
}

// WithURL returns a copy of a website mission aimed at another start URL.
func (m *Mission) WithURL(raw string) (*Mission, error) {
	if m.Source.Type != "website" {
		return nil, fmt.Errorf("mission %q does not crawl a website", m.Name)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf("url must be an absolute http(s) URL without credentials")
	}
	c := *m
	c.Source.URL = u.String()
	return &c, nil
}

type SourceCell struct {
	Key     string         `json:"key,omitempty"`
	Content string         `json:"content"`
	Context map[string]any `json:"context,omitempty"`
}

type Budget struct {
	MaxUSD float64 `json:"max_usd"`
}

type Verify struct {
	Mode          string   `json:"mode"`
	MinConfidence *float64 `json:"min_confidence,omitempty"`
}

// Threshold returns the effective minimum confidence.
func (v Verify) Threshold() float64 {
	if v.MinConfidence == nil {
		return DefaultMinConfidence
	}
	return *v.MinConfidence
}

type Heal struct {
	Bandage string `json:"bandage,omitempty"`
	Fix     string `json:"fix,omitempty"`
}

type Policy struct {
	Automatic []string `json:"automatic,omitempty"`
	AskMe     []string `json:"ask_me,omitempty"`
}

// SkillLookup reports whether a skill exists and which cell types it accepts.
type SkillLookup interface {
	SkillSupports(name, cellType string) (exists, supports bool)
}

var compiled = mustCompile()

func mustCompile() *jsonschema.Schema {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
	if err != nil {
		panic(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("mission.json", doc); err != nil {
		panic(err)
	}
	return c.MustCompile("mission.json")
}

// Parse validates YAML bytes and returns the mission. skills may be nil to
// skip the registry check.
func Parse(data []byte, skills SkillLookup) (*Mission, error) {
	var raw any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	// Round-trip through JSON so the validator sees plain JSON types.
	jsonBytes, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("mission must be a mapping with string keys: %w", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(jsonBytes))
	if err != nil {
		return nil, err
	}
	if err := compiled.Validate(doc); err != nil {
		return nil, fmt.Errorf("schema: %s", flatten(err))
	}

	var m Mission
	if err := json.Unmarshal(jsonBytes, &m); err != nil {
		return nil, err
	}
	applyDefaults(&m)
	if err := checkSemantics(&m, skills); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	m.Checksum = hex.EncodeToString(sum[:])
	return &m, nil
}

func applyDefaults(m *Mission) {
	if m.Bees == 0 {
		m.Bees = DefaultBees
	}
	if m.Verify.Mode == "" {
		m.Verify.Mode = DefaultVerifyMode
	}
	for i := range m.Source.Cells {
		if m.Source.Cells[i].Key == "" {
			m.Source.Cells[i].Key = fmt.Sprintf("cell-%d", i+1)
		}
		if m.Source.Cells[i].Context == nil {
			m.Source.Cells[i].Context = map[string]any{}
		}
	}
}

func checkSemantics(m *Mission, skills SkillLookup) error {
	var errs []error
	seen := map[string]bool{}
	for _, c := range m.Source.Cells {
		if seen[c.Key] {
			errs = append(errs, fmt.Errorf("source: duplicate cell key %q", c.Key))
		}
		seen[c.Key] = true
		if m.Priority != "" {
			if v, ok := c.Context[m.Priority]; ok {
				if _, isNum := v.(float64); !isNum {
					errs = append(errs, fmt.Errorf("source: cell %q: priority field %q must be a number", c.Key, m.Priority))
				}
			}
		}
	}
	if skills != nil {
		for _, name := range m.Skills {
			exists, supports := skills.SkillSupports(name, m.Cell)
			switch {
			case !exists:
				errs = append(errs, fmt.Errorf("skills: unknown skill %q", name))
			case !supports:
				errs = append(errs, fmt.Errorf("skills: %q does not accept cell type %q", name, m.Cell))
			}
		}
	}
	return errors.Join(errs...)
}

// Demand returns a cell's priority value (0 when absent).
func (m *Mission) Demand(c SourceCell) float64 {
	if m.Priority == "" {
		return 0
	}
	v, _ := c.Context[m.Priority].(float64)
	return v
}

// LoadDir parses every *.yaml / *.yml file in dir. It returns all valid
// missions and one joined error naming each bad file.
func LoadDir(dir string, skills SkillLookup) (map[string]*Mission, error) {
	var paths []string
	for _, pat := range []string{"*.yaml", "*.yml"} {
		p, err := filepath.Glob(filepath.Join(dir, pat))
		if err != nil {
			return nil, err
		}
		paths = append(paths, p...)
	}
	sort.Strings(paths)

	out := map[string]*Mission{}
	var errs []error
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		m, err := Parse(data, skills)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(p), err))
			continue
		}
		if prev, dup := out[m.Name]; dup {
			errs = append(errs, fmt.Errorf("%s: mission %q already defined in %s", filepath.Base(p), m.Name, filepath.Base(prev.File)))
			continue
		}
		m.File = p
		out[m.Name] = m
	}
	return out, errors.Join(errs...)
}

// flatten turns a nested validation error into "path: message; ..." lines.
func flatten(err error) string {
	var ve *jsonschema.ValidationError
	if !errors.As(err, &ve) {
		return err.Error()
	}
	var msgs []string
	var walk func(e *jsonschema.ValidationError)
	walk = func(e *jsonschema.ValidationError) {
		if len(e.Causes) == 0 {
			loc := "/" + strings.Join(e.InstanceLocation, "/")
			msgs = append(msgs, fmt.Sprintf("%s: %s", loc, e.ErrorKind))
			return
		}
		for _, c := range e.Causes {
			walk(c)
		}
	}
	walk(ve)
	return strings.Join(msgs, "; ")
}
