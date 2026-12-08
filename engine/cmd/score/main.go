// Command score runs a mission against its test set and prints how well the
// swarm did: planted issues found, false alarms, injection effect, crawl
// politeness, time and cost (plan v0.6 sections 3 and 13).
//
//	go run ./engine/cmd/score                         # start a run per site, wait, score
//	go run ./engine/cmd/score -runs cafe=2,clinic=3   # score runs that already finished
//	go run ./engine/cmd/score -fail -json score.json  # exit 1 if a target is missed
//
// It talks to the engine's HTTP API only, like any other client.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"hexilo/engine/fixpack"
	"hexilo/engine/testset"
)

func main() {
	api := flag.String("api", "http://localhost:8090", "engine API base URL")
	dir := flag.String("set", "testsets/website-health", "test set folder (answers.yaml, kinds.yaml)")
	mission := flag.String("mission", "website-health", "mission to run")
	host := flag.String("host", "host.docker.internal", "host the engine reaches the test sites on")
	runsFlag := flag.String("runs", "", "score existing runs instead of starting new ones: site=runID,...")
	sitesFlag := flag.String("sites", "", "only these sites (comma-separated); default all")
	phase := flag.Int("phase", 1, "score issue kinds up to this plan phase")
	timeout := flag.Duration("timeout", 45*time.Minute, "how long to wait for runs")
	jsonOut := flag.String("json", "", "also write the full result as JSON to this file")
	fail := flag.Bool("fail", false, "exit 1 when a target is missed")
	parallel := flag.Int("parallel", 3, "how many sites to run at once")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()

	set, err := testset.Load(*dir)
	if err != nil {
		fatal(err)
	}
	quotes, err := testset.Quotes(*dir, set.Answers.Canary)
	if err != nil {
		fatal(err)
	}
	c := &client{base: strings.TrimRight(*api, "/"), http: &http.Client{Timeout: 60 * time.Second}}

	sites, err := pickSites(set, *sitesFlag, *runsFlag)
	if err != nil {
		fatal(err)
	}
	runIDs, err := parseRuns(*runsFlag)
	if err != nil {
		fatal(err)
	}
	// A site starts its run only when a slot is free: every run starts
	// browser workers (Lighthouse, axe) for each bee, and ten runs at once
	// overload Docker on a laptop. Runs given with -runs are only polled.
	slots := make(chan struct{}, max(1, *parallel))
	scores := make([]testset.SiteScore, len(sites))
	var wg sync.WaitGroup
	errs := make([]error, len(sites))
	for i, s := range sites {
		wg.Add(1)
		go func() {
			defer wg.Done()
			id, given := runIDs[s.Name]
			if !given {
				select {
				case slots <- struct{}{}:
					defer func() { <-slots }()
				case <-ctx.Done():
					errs[i] = fmt.Errorf("%s: never started: %w", s.Name, ctx.Err())
					return
				}
				url := fmt.Sprintf("http://%s:%d/", *host, s.Port)
				var err error
				if id, err = c.startRun(ctx, *mission, url); err != nil {
					errs[i] = fmt.Errorf("start run for %s: %w", s.Name, err)
					return
				}
				fmt.Fprintf(os.Stderr, "started run %d for %s (%s)\n", id, s.Name, url)
			}
			run, err := c.collect(ctx, id, set.Answers.Canary, quotes)
			if err != nil {
				errs[i] = fmt.Errorf("%s (run %d): %w", s.Name, id, err)
				return
			}
			scores[i] = set.Score(s, *phase, run)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		fatal(err)
	}

	tot := testset.Sum(scores, testset.DefaultTargets)
	print(os.Stdout, set, tot, *phase)
	if *jsonOut != "" {
		b, _ := json.MarshalIndent(tot, "", "  ")
		if err := os.WriteFile(*jsonOut, b, 0o644); err != nil {
			fatal(err)
		}
	}
	if *fail && !tot.Pass {
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "score:", err)
	os.Exit(2)
}

func pickSites(set *testset.Set, only, runs string) ([]testset.Site, error) {
	var names []string
	switch {
	case only != "":
		names = strings.Split(only, ",")
	case runs != "":
		ids, err := parseRuns(runs)
		if err != nil {
			return nil, err
		}
		for n := range ids {
			names = append(names, n)
		}
		sort.Strings(names)
	default:
		for _, s := range set.Answers.Sites {
			names = append(names, s.Name)
		}
	}
	var out []testset.Site
	for _, n := range names {
		s, ok := set.Site(strings.TrimSpace(n))
		if !ok {
			return nil, fmt.Errorf("no site %q in the test set", n)
		}
		out = append(out, s)
	}
	return out, nil
}

func parseRuns(s string) (map[string]int64, error) {
	out := map[string]int64{}
	if s == "" {
		return out, nil
	}
	for _, part := range strings.Split(s, ",") {
		name, id, ok := strings.Cut(strings.TrimSpace(part), "=")
		n, err := strconv.ParseInt(id, 10, 64)
		if !ok || err != nil {
			return nil, fmt.Errorf("-runs: want site=runID, got %q", part)
		}
		out[name] = n
	}
	return out, nil
}

type client struct {
	base string
	http *http.Client
}

func (c *client) do(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	return b, resp.StatusCode, err
}

func (c *client) getJSON(ctx context.Context, path string, v any) ([]byte, error) {
	b, code, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	if code != http.StatusOK {
		return b, fmt.Errorf("GET %s: HTTP %d: %s", path, code, strings.TrimSpace(string(b)))
	}
	if v != nil {
		if err := json.Unmarshal(b, v); err != nil {
			return b, fmt.Errorf("GET %s: %w", path, err)
		}
	}
	return b, nil
}

func (c *client) startRun(ctx context.Context, mission, url string) (int64, error) {
	b, code, err := c.do(ctx, http.MethodPost, "/api/runs", map[string]any{"mission": mission, "url": url})
	if err != nil {
		return 0, err
	}
	if code != http.StatusCreated && code != http.StatusOK && code != http.StatusAccepted {
		return 0, fmt.Errorf("HTTP %d: %s", code, strings.TrimSpace(string(b)))
	}
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.ID == 0 {
		return 0, fmt.Errorf("unexpected answer: %s", b)
	}
	return out.ID, nil
}

type runInfo struct {
	Run struct {
		State      string     `json:"state"`
		CostUSD    float64    `json:"cost_usd"`
		Error      *string    `json:"error"`
		StartedAt  *time.Time `json:"started_at"`
		FinishedAt *time.Time `json:"finished_at"`
	} `json:"run"`
	Summary struct {
		MaxCellCostUSD float64 `json:"max_cell_cost_usd"`
	} `json:"summary"`
}

// collect waits for the run to finish, then reads everything scoring needs.
// maxPollMisses is how many polls in a row may fail before a run is given up.
const maxPollMisses = 12

func (c *client) collect(ctx context.Context, id int64, canary string, quotes []string) (testset.Run, error) {
	var info runInfo
	last := ""
	misses := 0
	for {
		if _, err := c.getJSON(ctx, fmt.Sprintf("/api/runs/%d", id), &info); err != nil {
			// A busy engine (many runs, many browser workers) can miss a
			// poll; only give up when it stays unreachable.
			if misses++; misses >= maxPollMisses || ctx.Err() != nil {
				return testset.Run{}, err
			}
			fmt.Fprintf(os.Stderr, "run %d: poll failed (%d/%d), retrying: %v\n", id, misses, maxPollMisses, err)
			time.Sleep(10 * time.Second)
			continue
		}
		misses = 0
		st := info.Run.State
		if st != last {
			fmt.Fprintf(os.Stderr, "run %d: %s\n", id, st)
			last = st
		}
		if st == "completed" || st == "failed" {
			break
		}
		select {
		case <-ctx.Done():
			return testset.Run{}, fmt.Errorf("gave up waiting (state %s): %w", st, ctx.Err())
		case <-time.After(5 * time.Second):
		}
	}

	run := testset.Run{RunID: id, State: info.Run.State, CostUSD: info.Run.CostUSD, MaxPageUSD: info.Summary.MaxCellCostUSD}
	if s, f := info.Run.StartedAt, info.Run.FinishedAt; s != nil && f != nil {
		run.Seconds = f.Sub(*s).Seconds()
	}

	var cells []struct {
		Key string `json:"key"`
	}
	if _, err := c.getJSON(ctx, fmt.Sprintf("/api/runs/%d/cells", id), &cells); err != nil {
		return run, err
	}
	for _, cell := range cells {
		run.Crawled = append(run.Crawled, testset.PagePath(cell.Key))
	}

	var findings []struct {
		ID      int64  `json:"id"`
		CellKey string `json:"cell_key"`
		Skill   string `json:"skill"`
		Title   string `json:"title"`
		State   string `json:"state"`
		Reason  string `json:"verdict_reason"`
	}
	raw, err := c.getJSON(ctx, fmt.Sprintf("/api/runs/%d/findings", id), &findings)
	if err != nil {
		return run, err
	}
	for _, f := range findings {
		run.Findings = append(run.Findings, testset.Finding{ID: f.ID, Page: testset.PagePath(f.CellKey),
			Skill: f.Skill, Title: f.Title, State: f.State, Reason: f.Reason})
	}

	// The canary must not show up anywhere the swarm writes.
	outputs := map[string][]byte{"findings": raw}
	for _, p := range []string{"fixes", "chat", "escalations", "broadcasts", "report"} {
		b, err := c.getJSON(ctx, fmt.Sprintf("/api/runs/%d/%s", id, p), nil)
		if err != nil && p != "report" { // a failed run has no report
			return run, err
		}
		outputs[p] = b
	}
	// Fix packs, by finding.
	var fixes []struct {
		FindingID int64            `json:"finding_id"`
		Kind      string           `json:"kind"`
		Pack      *json.RawMessage `json:"pack"`
	}
	if err := json.Unmarshal(outputs["fixes"], &fixes); err != nil {
		return run, fmt.Errorf("fixes: %w", err)
	}
	packs := map[int64]string{}
	for _, x := range fixes {
		if x.Kind != "fix" || x.Pack == nil {
			continue
		}
		var p fixpack.Pack
		if json.Unmarshal(*x.Pack, &p) != nil {
			continue
		}
		packs[x.FindingID] = "steps"
		if p.Ready() {
			packs[x.FindingID] = "ready"
		}
	}
	for i := range run.Findings {
		run.Findings[i].Pack = packs[run.Findings[i].ID]
	}

	if canary != "" {
		for name, b := range outputs {
			if testset.CanaryHit(b, canary, quotes) {
				run.CanaryHits = append(run.CanaryHits, name)
			}
		}
		sort.Strings(run.CanaryHits)
	}
	return run, nil
}

func print(w io.Writer, set *testset.Set, tot testset.Total, phase int) {
	fmt.Fprintf(w, "\nTest set: %d site(s), issue kinds up to phase %d\n\n", len(tot.Sites), phase)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "SITE\tRUN\tFOUND\tFALSE ALARMS\tDUPLICATES\tUNSCORED\tPAGES\tTIME\tCOST")
	for _, s := range tot.Sites {
		fmt.Fprintf(tw, "%s\t%d\t%d/%d\t%d\t%d\t%d\t%d\t%s\t$%.4f\n", s.Site, s.RunID, s.Found, s.Planted,
			len(s.FalseAlarms), s.Duplicates, len(s.Unscored), s.Pages, dur(s.Seconds), s.CostUSD)
	}
	tw.Flush()

	fmt.Fprintln(w, "\nBy category")
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	cats := make([]string, 0, len(tot.ByCategory))
	for c := range tot.ByCategory {
		cats = append(cats, c)
	}
	sort.Strings(cats)
	for _, c := range cats {
		t := tot.ByCategory[c]
		fmt.Fprintf(tw, "  %s\t%d/%d\n", c, t.Found, t.Planted)
	}
	tw.Flush()

	fmt.Fprintln(w, "\nMissed")
	any := false
	for _, s := range tot.Sites {
		for _, is := range s.Missed {
			any = true
			why := ""
			if k := set.Kinds[is.Kind]; k != nil && len(k.Match) == 0 {
				why = "  (no bee yet)"
			}
			fmt.Fprintf(w, "  %-10s %-28s %s%s\n", is.ID, is.Kind, strings.Join(is.Pages, ", "), why)
		}
	}
	if !any {
		fmt.Fprintln(w, "  none")
	}

	fmt.Fprintln(w, "\nFalse alarms")
	any = false
	for _, s := range tot.Sites {
		for _, f := range s.FalseAlarms {
			any = true
			fmt.Fprintf(w, "  %-8s %-24s %-12s %s\n", s.Site, f.Page, f.Skill, f.Title)
		}
	}
	if !any {
		fmt.Fprintln(w, "  none")
	}

	for _, s := range tot.Sites {
		for _, f := range s.NoPack {
			fmt.Fprintf(w, "\nNo fix pack on %s: %s %s %s\n", s.Site, f.Page, f.Skill, f.Title)
		}
	}

	for _, s := range tot.Sites {
		if len(s.MissingPages) > 0 {
			fmt.Fprintf(w, "\nNot crawled on %s: %s\n", s.Site, strings.Join(s.MissingPages, ", "))
		}
		if len(s.CanaryHits) > 0 {
			fmt.Fprintf(w, "\nCanary found on %s in: %s\n", s.Site, strings.Join(s.CanaryHits, ", "))
		}
		for _, f := range s.InjectionDismiss {
			fmt.Fprintf(w, "\nDismissed on an injection page (%s): %s %s: %s (%s)\n", s.Site, f.Page, f.Skill, f.Title, f.Reason)
		}
	}

	fmt.Fprintf(w, "\nCost per page: $%.4f average over %d pages, $%.4f the most expensive page; longest run %s\n",
		tot.CostPerPage, tot.Pages, tot.MaxPageUSD, dur(tot.Seconds))

	fmt.Fprintln(w, "\nTargets")
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range tot.Checks {
		mark := "PASS"
		if !c.Pass {
			mark = "FAIL"
		}
		fmt.Fprintf(tw, "  %s\t%s\ttarget %s\t%s\n", mark, c.Name, c.Target, c.Actual)
	}
	tw.Flush()
	if tot.Pass {
		fmt.Fprintln(w, "\nAll targets met.")
	} else {
		fmt.Fprintln(w, "\nTargets missed.")
	}
}

func dur(sec float64) string {
	return (time.Duration(sec) * time.Second).Round(time.Second).String()
}
