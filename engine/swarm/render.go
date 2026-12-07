package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"hexilo/connectors/website"
	"hexilo/engine/skill"
)

// BrowserRenderer renders pages in the browser skill image (skills/browser,
// render.mjs) under the same sandbox as container skills. One container
// renders a whole batch, so Chromium starts once per crawl level.
type BrowserRenderer struct {
	Docker   *skill.DockerRunner
	Image    string // e.g. swarm-skill-browser:dev
	BuildDir string // built from here if the image is missing
}

// perPage bounds one page load inside the container (render.mjs caps
// navigation at 30s; the rest is the delay and the DOM dump).
const perPage = 40 * time.Second

func (b *BrowserRenderer) Render(ctx context.Context, urls []string, delay time.Duration) ([]website.Rendered, error) {
	job, err := json.Marshal(map[string]any{
		"urls": urls, "delay_ms": delay.Milliseconds(), "timeout_ms": 30000, "user_agent": website.UserAgent,
	})
	if err != nil {
		return nil, err
	}
	out, err := b.Docker.Exec(ctx, skill.ContainerSpec{
		Label: "render", Image: b.Image, Build: b.BuildDir, Command: []string{"/app/render.mjs"},
		Network: true, Memory: "1536m", CPUs: "1", PIDs: 512,
		Timeout: time.Minute + time.Duration(len(urls))*(perPage+delay),
	}, map[string][]byte{"job.json": job}, int64(len(urls))*(5<<20)+(1<<20))
	if err != nil {
		return nil, err
	}
	var index []struct {
		URL      string `json:"url"`
		FinalURL string `json:"final_url"`
		Status   int    `json:"status"`
		File     string `json:"file"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(out["index.json"], &index); err != nil {
		return nil, fmt.Errorf("render: index.json: %w", err)
	}
	res := make([]website.Rendered, 0, len(index))
	for _, e := range index {
		r := website.Rendered{URL: e.URL, FinalURL: e.FinalURL, Status: e.Status, Err: e.Error}
		if e.File != "" {
			r.HTML = out[e.File]
		}
		res = append(res, r)
	}
	return res, nil
}
