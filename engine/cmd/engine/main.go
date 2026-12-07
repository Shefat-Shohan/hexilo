// Command engine runs the swarm engine: queen loop, scheduler and HTTP API.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"hexilo/api"
	"hexilo/engine/aiskill"
	"hexilo/engine/config"
	"hexilo/engine/db"
	"hexilo/engine/events"
	"hexilo/engine/heal"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/skill"
	"hexilo/engine/storage"
	"hexilo/engine/store"
	"hexilo/engine/swarm"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("engine stopped", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: parseLevel(cfg.LogLevel)})))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	files, err := storage.NewLocalStorage(cfg.DataDir)
	if err != nil {
		return err
	}
	slog.Info("storage ready", "backend", "local", "root", files.Root())

	pool, err := db.Connect(ctx, cfg.DatabaseURL, 60*time.Second)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	slog.Info("database ready")

	if err := llm.SetPrices(cfg.ModelPrices); err != nil {
		return err
	}
	q := &queen.Queen{}
	if cfg.LLMProvider == "openai" {
		p, err := llm.NewOpenAI(llm.OpenAIConfig{APIKey: cfg.OpenAIKey, BaseURL: cfg.OpenAIURL,
			QueenModel: cfg.QueenModel, BeeModel: cfg.BeeModel, QueenEffort: cfg.QueenEffort})
		if err != nil {
			return err
		}
		q.Provider = p
		if _, ok := llm.PriceFor(cfg.QueenModel); !ok {
			slog.Error("no price for queen model: its cost is recorded as 0 and run budgets cannot stop it; add it to SWARM_MODEL_PRICES", "model", cfg.QueenModel)
		}
		slog.Info("queen ready", "provider", "openai", "model", cfg.QueenModel, "effort", cfg.QueenEffort)
	} else {
		slog.Info("queen ready", "provider", "none", "note", "findings are verified by rules only")
	}

	// Skills: builtin rules, AI bees, plus container skills from SWARM_SKILLS_DIR.
	skills := skill.NewRegistry()
	aiskill.Register(skills, q.Provider)
	// Model skills (role cards) run on the bee model, so they need no Docker.
	exec := &skill.Executor{Model: aiskill.RoleCardRunner(q.Provider)}
	runners := []string{skill.RunnerModel}
	if cfg.ContainerSkills {
		docker := &skill.DockerRunner{Bin: cfg.DockerBin}
		if err := docker.Available(ctx); err != nil {
			slog.Warn("container skills disabled", "err", err)
		} else {
			exec.Docker = docker
			runners = nil // every kind
		}
	}
	if err := skills.LoadManifestsOf(cfg.SkillsDir, runners...); err != nil {
		return err
	}
	slog.Info("skills ready", "skills", skills.Names(), "containers", exec.Docker != nil)

	// Missions: invalid files are reported and skipped; valid ones still load.
	missions, err := mission.LoadDir(cfg.MissionsDir, skills)
	if err != nil {
		slog.Error("some missions failed to load", "err", err)
	}
	st := &store.Store{Pool: pool}
	for _, m := range missions {
		def, _ := json.Marshal(m)
		if err := st.UpsertMission(ctx, m.Name, def, m.Checksum); err != nil {
			return err
		}
	}
	slog.Info("missions ready", "count", len(missions))

	engine := &swarm.Engine{Store: st, Files: files, Skills: skills, Exec: exec, Queen: q, Missions: missions,
		AllowedHosts: cfg.AllowedHosts, CrawlAllowPrivate: cfg.CrawlAllowPrivate,
		Writer:    &heal.Writer{Provider: q.Provider},
		RepoRoots: cfg.RepoRoots, WorkDir: filepath.Join(cfg.DataDir, "work")}
	if exec.Docker != nil {
		engine.Sandbox = &swarm.Sandbox{Docker: exec.Docker}
	} else {
		slog.Info("code fixes cannot be proven: the test sandbox needs Docker")
	}
	for _, m := range missions {
		if m.Policy == nil {
			continue
		}
		for _, a := range append(append([]string{}, m.Policy.Automatic...), m.Policy.AskMe...) {
			if !slices.Contains(heal.Known, strings.ToLower(strings.TrimSpace(a))) {
				slog.Warn("mission policy names an unknown action; it has no effect", "mission", m.Name, "action", a, "known", heal.Known)
			}
		}
	}
	if exec.Docker != nil {
		// JavaScript-built sites are rendered with the browser skills' image.
		engine.Renderer = &swarm.BrowserRenderer{Docker: exec.Docker, Image: "swarm-skill-browser:dev",
			BuildDir: filepath.Join(cfg.SkillsDir, "browser")}
		// Image missions render the pages they build with the same image.
		engine.Shooter = &swarm.Shooter{Docker: exec.Docker, Image: "swarm-skill-browser:dev",
			BuildDir: filepath.Join(cfg.SkillsDir, "browser")}
	} else {
		slog.Info("browser rendering disabled: needs container skills")
	}
	switch {
	case len(cfg.AllowedHosts) == 0:
		slog.Info("website runs disabled: SWARM_ALLOWED_HOSTS is empty")
	case swarm.HostAllowed(cfg.AllowedHosts, "any-host.invalid"):
		slog.Warn("SWARM_ALLOWED_HOSTS allows every host; only use this on a development machine")
	default:
		slog.Info("website runs allowed", "hosts", cfg.AllowedHosts)
	}
	if cfg.CrawlAllowPrivate {
		slog.Warn("SWARM_CRAWL_ALLOW_PRIVATE is on: the crawler may reach private and loopback addresses")
	}
	// Live updates: one LISTEN connection fans run events out to browsers.
	hub := events.NewHub()
	go hub.Run(ctx, pool)

	if err := engine.Start(ctx, pool, cfg.Workers); err != nil {
		return err
	}

	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: (&api.Server{Version: version, DB: pool, Started: time.Now(), Swarm: engine, Runs: st, Events: hub, Heal: engine,
			Brain: engine, Board: st, Files: files}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		slog.Info("http listening", "addr", cfg.HTTPAddr, "env", cfg.Env, "version", version)
		if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	httpErr := srv.Shutdown(shutdownCtx)
	// Running bees hand their cells back; River re-runs the job on next start.
	if err := engine.Stop(shutdownCtx); err != nil {
		slog.Warn("job shutdown", "err", err)
	}
	return httpErr
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
