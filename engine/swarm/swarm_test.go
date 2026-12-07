package swarm

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"hexilo/engine/db"
	"hexilo/engine/llm"
	"hexilo/engine/mission"
	"hexilo/engine/queen"
	"hexilo/engine/skill"
	"hexilo/engine/storage"
	"hexilo/engine/store"
)

// testPool connects to SWARM_TEST_DATABASE_URL and resets its schema. The
// database name must end in "_test" so a real database is never wiped.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("SWARM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set SWARM_TEST_DATABASE_URL (a database whose name ends in _test) to run integration tests")
	}
	ctx := context.Background()
	pool, err := db.Connect(ctx, url, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var name string
	if err := pool.QueryRow(ctx, `SELECT current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(name, "_test") {
		t.Fatalf("refusing to reset database %q: name must end in _test", name)
	}
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public`); err != nil {
		t.Fatal(err)
	}
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

func testMission(t *testing.T, cells int, extra string) *mission.Mission {
	t.Helper()
	var b strings.Builder
	b.WriteString("mission: it\nsource:\n  type: list\n  cells:\n")
	for i := 0; i < cells; i++ {
		content := "all fine here"
		switch i % 4 {
		case 0:
			content = "the the problem"
		case 1:
			content = ""
		}
		fmt.Fprintf(&b, "    - key: c%d\n      content: %q\n      context: { traffic: %d }\n", i, content, i)
	}
	b.WriteString("cell: text\npriority: traffic\nskills: [double-words, empty-text, flaky]\nbees: 8\n")
	b.WriteString(extra)
	reg := testRegistry()
	m, err := mission.Parse([]byte(b.String()), reg)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// flaky reports a low-confidence finding on every cell: the rules pass must reject it.
func testRegistry() *skill.Registry {
	reg := skill.NewRegistry()
	reg.RegisterBuiltin("flaky", []string{"text"}, func(context.Context, skill.Cell, []byte) ([]skill.Finding, error) {
		return []skill.Finding{{Severity: "info", Title: "maybe something", Confidence: 0.1}}, nil
	})
	return reg
}

func startEngine(t *testing.T, pool *pgxpool.Pool, m *mission.Mission, q *queen.Queen, opts ...func(*Engine)) *Engine {
	t.Helper()
	files, err := storage.NewLocalStorage(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &Engine{
		Store: &store.Store{Pool: pool}, Files: files, Skills: testRegistry(), Exec: &skill.Executor{},
		Queen: q, Missions: map[string]*mission.Mission{m.Name: m},
	}
	for _, o := range opts {
		o(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := e.Start(ctx, pool, 5); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		sctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		_ = e.Stop(sctx)
	})
	return e
}

func waitDone(t *testing.T, s *store.Store, runID int64) *store.Run {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		run, err := s.GetRun(context.Background(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if run.State == store.RunCompleted || run.State == store.RunFailed {
			return run
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("run did not finish in 60s")
	return nil
}

func TestRunEndToEndRulesOnly(t *testing.T) {
	pool := testPool(t)
	m := testMission(t, 40, "")
	e := startEngine(t, pool, m, &queen.Queen{})
	ctx := context.Background()

	runID, err := e.StartRun(ctx, RunRequest{Mission: m.Name, BudgetUSD: -1})
	if err != nil {
		t.Fatal(err)
	}
	run := waitDone(t, e.Store, runID)
	if run.State != store.RunCompleted {
		t.Fatalf("run %s: %v", run.State, run.Error)
	}
	sum, err := e.Store.RunSummary(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	// 40 cells: 10 with a doubled word, 10 empty, 20 fine. flaky fires on all 40 and is rejected.
	if sum.Cells[store.CellIssue] != 20 || sum.Cells[store.CellClean] != 20 {
		t.Fatalf("cells: %v", sum.Cells)
	}
	if sum.Findings["confirmed"] != 20 || sum.Findings["rejected"] != 40 || sum.Findings["suspected"] != 0 {
		t.Fatalf("findings: %v", sum.Findings)
	}
	if sum.SkillRuns != 120 || sum.SkillErrors != 0 {
		t.Fatalf("skill runs: %d errors: %d", sum.SkillRuns, sum.SkillErrors)
	}
	// Every finding has a verdict reason and a verifier.
	all, _ := e.Store.ListFindings(ctx, runID, "")
	for _, f := range all {
		if f.VerdictReason == nil || f.VerifiedBy == nil {
			t.Fatalf("finding %d not verified: %+v", f.ID, f)
		}
	}
}

// claimingProvider confirms the first finding id it is shown in each call
// and rejects the rest, so the test can tell queen verdicts from rules.
type claimingProvider struct {
	mu    sync.Mutex
	calls int
}

var idRe = regexp.MustCompile(`"id": (\d+)`)

func (p *claimingProvider) Model(llm.Role) string { return "gpt-5" }
func (p *claimingProvider) Complete(_ context.Context, r llm.Request) (*llm.Response, error) {
	if r.System == firstSystem {
		// The first broadcast: free, so the budget below is the verifier's.
		return &llm.Response{Text: `{"goal":"test","rules":[],"priorities":[],"escalate_below":0}`, Model: "gpt-5"}, nil
	}
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	var parts []string
	for i, m := range idRe.FindAllStringSubmatch(r.Prompt, -1) {
		d := "reject"
		if i == 0 {
			d = "confirm"
		}
		parts = append(parts, fmt.Sprintf(`{"finding_id":%s,"decision":"%s","merge_into":0,"reason":"test"}`, m[1], d))
	}
	return &llm.Response{
		Text:  `{"verdicts":[` + strings.Join(parts, ",") + `]}`,
		Model: "gpt-5",
		// 1M input tokens at $1.25 = $1.25 per call: the first call breaks a $1 budget.
		Usage: llm.Usage{InputTokens: 1_000_000},
	}, nil
}

func TestRunQueenAndBudget(t *testing.T) {
	pool := testPool(t)
	m := testMission(t, 8, "budget: { max_usd: 1 }\n")
	p := &claimingProvider{}
	e := startEngine(t, pool, m, &queen.Queen{Provider: p})
	ctx := context.Background()

	runID, err := e.StartRun(ctx, RunRequest{Mission: m.Name, BudgetUSD: -1})
	if err != nil {
		t.Fatal(err)
	}
	run := waitDone(t, e.Store, runID)
	if run.State != store.RunCompleted {
		t.Fatalf("run %s: %v", run.State, run.Error)
	}
	// 4 cells have findings that survive the rules. The first queen call costs
	// $1.25, exceeding the $1 cap, so the other 3 cells fall back to rules.
	if p.calls != 1 {
		t.Fatalf("queen called %d times, want 1", p.calls)
	}
	if !run.BudgetExhausted || run.CostUSD < 1.24 || run.CostUSD > 1.26 {
		t.Fatalf("budget not enforced: exhausted=%v cost=%v", run.BudgetExhausted, run.CostUSD)
	}
	confirmed, _ := e.Store.ListFindings(ctx, runID, "confirmed")
	var byQueen, byRules int
	for _, f := range confirmed {
		if strings.HasPrefix(*f.VerifiedBy, "queen:") {
			byQueen++
		} else if strings.Contains(*f.VerdictReason, "budget reached") {
			byRules++
		}
	}
	if byQueen != 1 || byRules != 3 {
		t.Fatalf("queen confirmed %d (want 1), budget fallback confirmed %d (want 3)", byQueen, byRules)
	}
	sum, _ := e.Store.RunSummary(ctx, runID)
	if sum.LLMCalls != 2 || sum.InputTokens != 1_000_000 { // the first broadcast + one verify
		t.Fatalf("llm calls not recorded: %+v", sum)
	}
	// The verify call is charged to its cell; the broadcast is run-level.
	if sum.CellCostUSD < 1.24 || sum.CellCostUSD > 1.26 || sum.MaxCellCostUSD != sum.CellCostUSD {
		t.Fatalf("cell cost: total %v max %v", sum.CellCostUSD, sum.MaxCellCostUSD)
	}
	costs, err := e.Store.CellCosts(ctx, runID)
	if err != nil {
		t.Fatal(err)
	}
	if len(costs) != 1 || costs[0].Calls != 1 || costs[0].Key == "" {
		t.Fatalf("cell costs: %+v", costs)
	}
}

func TestCellFromContext(t *testing.T) {
	ctx := context.Background()
	if store.CellFrom(ctx) != 0 {
		t.Fatal("no cell should read as 0")
	}
	if got := store.CellFrom(store.WithCell(ctx, 42)); got != 42 {
		t.Fatalf("got %d", got)
	}
}

// Many bees, many cells: every cell is claimed exactly once.
func TestClaimCellNoDoubleClaims(t *testing.T) {
	pool := testPool(t)
	m := testMission(t, 4, "")
	e := startEngine(t, pool, m, &queen.Queen{})
	ctx := context.Background()
	if err := e.Stop(ctx); err != nil { // keep River from claiming; we claim by hand
		t.Fatal(err)
	}

	var runID int64
	if err := pool.QueryRow(ctx, `INSERT INTO hives (kind, key, name) VALUES ('list','claim','claim') RETURNING id`).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO runs (hive_id, mission_name, mission, state) VALUES ($1, 'x', '{}', 'scanning') RETURNING id`, runID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	const n = 500
	if _, err := pool.Exec(ctx, `INSERT INTO cells (run_id, key, type, demand) SELECT $1, 'k' || g, 'text', g FROM generate_series(1, $2) g`, runID, n); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	seen := map[int64]int{}
	var order []float64
	var wg sync.WaitGroup
	for b := 0; b < 25; b++ {
		wg.Add(1)
		go func(b int) {
			defer wg.Done()
			for {
				c, err := e.Store.ClaimCell(ctx, runID, fmt.Sprintf("bee%d", b))
				if err != nil {
					t.Error(err)
					return
				}
				if c == nil {
					return
				}
				mu.Lock()
				seen[c.ID]++
				order = append(order, c.Demand)
				mu.Unlock()
			}
		}(b)
	}
	wg.Wait()
	if len(seen) != n {
		t.Fatalf("claimed %d distinct cells, want %d", len(seen), n)
	}
	for id, k := range seen {
		if k != 1 {
			t.Fatalf("cell %d claimed %d times", id, k)
		}
	}
	// Claims follow demand: the first claim is the busiest cell.
	if order[0] < n-25 {
		t.Fatalf("first claim had demand %v; highest-demand cells should go first", order[0])
	}
}
