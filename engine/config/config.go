// Package config loads engine settings from the environment, with an
// optional .env file for local runs. Real environment variables win over .env.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
)

// Config holds all engine settings.
type Config struct {
	Env         string // development | production
	HTTPAddr    string // e.g. ":8080"
	DatabaseURL string // postgres://...
	DataDir     string // root folder for LocalStorage
	LogLevel    string // debug | info | warn | error

	SkillsDir   string // container skill manifests: <dir>/*/skill.yaml
	MissionsDir string // mission YAML files
	Workers     int    // concurrent River jobs (each scan job runs its own bees)

	ContainerSkills bool   // run container skills (needs a Docker daemon)
	DockerBin       string // docker CLI

	LLMProvider string // none | openai
	OpenAIKey   string
	OpenAIURL   string
	QueenModel  string
	BeeModel    string
	QueenEffort string // reasoning_effort; empty = model default
	ModelPrices string // overrides: "model=input/output/cached,..."

	AllowedHosts      []string // website runs may only crawl these hosts
	CrawlAllowPrivate bool     // allow private/loopback crawl targets (local testing only)

	RepoRoots []string // repo runs may only read git repositories inside these folders
}

// AllowedHost turns an allowlist entry into a host pattern. A pasted URL
// ("https://www.example.com/start") becomes its host ("www.example.com");
// ports and paths are dropped. "*.example.com" and "*" pass through.
func AllowedHost(entry string) string {
	e := strings.ToLower(strings.TrimSpace(entry))
	if i := strings.Index(e, "://"); i >= 0 {
		e = e[i+3:]
	}
	if i := strings.IndexAny(e, "/?#"); i >= 0 {
		e = e[:i]
	}
	if i := strings.LastIndex(e, "@"); i >= 0 {
		e = e[i+1:]
	}
	if strings.HasPrefix(e, "[") { // IPv6 literal
		if i := strings.Index(e, "]"); i >= 0 {
			return e[1:i]
		}
	}
	if i := strings.LastIndex(e, ":"); i >= 0 {
		e = e[:i]
	}
	return strings.TrimSuffix(e, ".")
}

// Load reads .env (if present) and the environment.
func Load() (Config, error) {
	if err := LoadDotEnv(".env"); err != nil {
		return Config{}, err
	}
	c := Config{
		Env:         get("SWARM_ENV", "development"),
		HTTPAddr:    get("SWARM_HTTP_ADDR", ":8080"),
		DatabaseURL: get("DATABASE_URL", ""),
		DataDir:     get("SWARM_DATA_DIR", "./data"),
		LogLevel:    get("SWARM_LOG_LEVEL", "info"),
		SkillsDir:   get("SWARM_SKILLS_DIR", "./skills"),
		MissionsDir: get("SWARM_MISSIONS_DIR", "./missions"),
		DockerBin:   get("SWARM_DOCKER_BIN", "docker"),
		LLMProvider: get("SWARM_LLM_PROVIDER", "none"),
		OpenAIKey:   get("OPENAI_API_KEY", ""),
		OpenAIURL:   get("OPENAI_BASE_URL", ""),
		QueenModel:  get("SWARM_QUEEN_MODEL", "gpt-5"),
		BeeModel:    get("SWARM_BEE_MODEL", "gpt-5-mini"),
		QueenEffort: get("SWARM_QUEEN_EFFORT", ""),
		ModelPrices: get("SWARM_MODEL_PRICES", ""),
	}
	var err error
	if c.Workers, err = getInt("SWARM_WORKERS", 10); err != nil {
		return Config{}, err
	}
	if c.ContainerSkills, err = getBool("SWARM_CONTAINER_SKILLS", true); err != nil {
		return Config{}, err
	}
	if c.CrawlAllowPrivate, err = getBool("SWARM_CRAWL_ALLOW_PRIVATE", false); err != nil {
		return Config{}, err
	}
	for _, h := range strings.Split(get("SWARM_ALLOWED_HOSTS", ""), ",") {
		if h = AllowedHost(h); h != "" {
			c.AllowedHosts = append(c.AllowedHosts, h)
		}
	}
	for _, r := range strings.Split(get("SWARM_REPO_ROOTS", "./samples"), ",") {
		if r = strings.TrimSpace(r); r != "" {
			c.RepoRoots = append(c.RepoRoots, r)
		}
	}
	if c.DatabaseURL == "" {
		return Config{}, errors.New("config: DATABASE_URL is required")
	}
	switch c.LLMProvider {
	case "none":
	case "openai":
		if c.OpenAIKey == "" {
			return Config{}, errors.New("config: SWARM_LLM_PROVIDER=openai needs OPENAI_API_KEY")
		}
	default:
		return Config{}, fmt.Errorf("config: SWARM_LLM_PROVIDER must be none or openai, got %q", c.LLMProvider)
	}
	return c, nil
}

func get(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func getInt(key string, def int) (int, error) {
	v := get(key, "")
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("config: %s must be a positive integer, got %q", key, v)
	}
	return n, nil
}

func getBool(key string, def bool) (bool, error) {
	v := get(key, "")
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("config: %s must be true or false, got %q", key, v)
	}
	return b, nil
}

// LoadDotEnv sets variables from a KEY=VALUE file without overriding ones
// already set. A missing file is not an error.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("config: open %s: %w", path, err)
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("config: %s:%d: expected KEY=VALUE", path, n)
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}
