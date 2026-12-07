package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"hexilo/engine/skill"
)

// Shooter renders a generated site in the browser skill image (shot.mjs),
// offline, and returns a full-page screenshot with each section's box.
type Shooter struct {
	Docker   *skill.DockerRunner
	Image    string // e.g. swarm-skill-browser:dev
	BuildDir string
}

// Shot is one render of a site.
type Shot struct {
	PNG        []byte
	PageHeight int          `json:"page_height"`
	Sections   []SectionBox `json:"sections"`
	Findings   []skill.Finding
	Where      map[int][]int64 // finding index -> the sections it is in
	Errors     []string        `json:"errors"`
}

// SectionBox is where a section landed on the rendered page.
type SectionBox struct {
	ID     int64 `json:"id"`
	Top    int   `json:"top"`
	Height int   `json:"height"`
}

// ErrNoShooter means the engine cannot render pages (no Docker).
var ErrNoShooter = errors.New("swarm: no browser to render the page (container skills are off)")

// Shoot renders site (index.html plus its files, by path) at width. With
// checks, axe-core runs on the page too.
func (s *Shooter) Shoot(ctx context.Context, site map[string][]byte, width int, checks bool) (*Shot, error) {
	if s == nil || s.Docker == nil {
		return nil, ErrNoShooter
	}
	job, _ := json.Marshal(map[string]any{"width": width, "height": 900, "axe": checks})
	files := map[string][]byte{"job.json": job}
	for p, b := range site {
		files["site/"+p] = b
	}
	out, err := s.Docker.Exec(ctx, skill.ContainerSpec{
		Label: "shot", Image: s.Image, Build: s.BuildDir, Command: []string{"/app/shot.mjs"},
		Network: false, Memory: "1536m", CPUs: "1", PIDs: 512, Timeout: 2 * time.Minute,
	}, files, 64<<20)
	if err != nil {
		return nil, err
	}
	var res struct {
		Shot
		Findings []struct {
			skill.Finding
			Sections []int64 `json:"sections"`
		} `json:"findings"`
	}
	if err := json.Unmarshal(out["result.json"], &res); err != nil {
		return nil, fmt.Errorf("shot: result.json: %w", err)
	}
	shot := res.Shot
	shot.Where = map[int][]int64{}
	for i, f := range res.Findings {
		shot.Findings = append(shot.Findings, f.Finding)
		if len(f.Sections) > 0 {
			shot.Where[i] = f.Sections
		}
	}
	shot.PNG = out["shot.png"]
	if len(shot.PNG) == 0 {
		return nil, errors.New("shot: no screenshot")
	}
	return &shot, nil
}
