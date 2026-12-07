# Swarm

One smart queen model coordinates many cheap bees that check and heal a hive
(a website, a catalog, a repo). See [Swarm Platform Plan.md](Swarm%20Platform%20Plan.md).

**Status:** Phase 4 (healing and policy) built. After verifying, fixer bees
prepare a bandage and/or fix for every confirmed finding; the mission's policy
applies safe ones on its own and the rest wait for approval in the web app.
A fix is "healed" only when a bee re-checks the cell and the problem is gone.
Reports export as a printable HTML page. Phases 1-3 (engine core, website
health, live hive map) are done.

## Run everything

```powershell
Copy-Item .env.example .env   # then set POSTGRES_PASSWORD
docker compose up -d --build
```

| Service | URL |
|---|---|
| Web app | http://localhost:3000 |
| Engine API | http://localhost:8090/api/status |
| Postgres (pgvector) | localhost:5442 |

Host ports avoid Laragon's defaults (Postgres 5432, Apache 8080). Change them in `.env`.

## Run a mission

```powershell
curl.exe -s localhost:8090/api/missions
curl.exe -s -X POST localhost:8090/api/runs -H "content-type: application/json" -d '{\"mission\":\"dummy-text\"}'
curl.exe -s localhost:8090/api/runs/1                      # state, cell counts, findings, cost
curl.exe -s "localhost:8090/api/runs/1/findings?state=confirmed"
```

| Endpoint | |
|---|---|
| `GET /api/missions` | loaded missions |
| `POST /api/runs` | `{"mission": "...", "budget_usd": 0.5, "url": "https://..."}` (budget optional; url for website missions) |
| `GET /api/runs` | 50 most recent runs |
| `GET /api/runs/{id}` | run plus summary: cells and findings by state, skill seconds, tokens, LLM cost |
| `GET /api/runs/{id}/findings?state=&cell=` | findings with verdict, reason and verifier (filter by state and/or cell id) |
| `GET /api/runs/{id}/cells` | cells, highest demand first |
| `GET /api/runs/{id}/report` | ranked fix list and per-page findings (completed runs; also saved to `reports/run_<id>/report.json`) |
| `GET /api/runs/{id}/events` | live updates as Server-Sent Events (see below) |
| `GET /api/runs/{id}/report.html` | the report as one printable page (`?download=1` to save it; print it to get a PDF) |
| `GET /api/runs/{id}/fixes?cell=` | bandages and fixes with state, policy, before/after and proof |
| `POST /api/fixes/{id}/approve` | approve a proposed fix; `{"after": "..."}` approves an edited version. For a manual fix this means "I applied it": the page is loaded again and re-checked |
| `POST /api/fixes/{id}/decline` | decline a proposed fix |
| `POST /api/fixes/{id}/recheck` | re-check a fix that was not healed |
| `POST /api/runs/{id}/fixes/approve-all` | approve every proposed fix the engine applies itself and that needs no text from you |

### Website health

Only sites you own: put their hosts in `SWARM_ALLOWED_HOSTS` in `.env` (for
example `example.com,*.example.com`; a pasted URL also works), restart the engine, then:

```powershell
curl.exe -s -X POST localhost:8090/api/runs -H "content-type: application/json" -d '{\"mission\":\"website-health\",\"url\":\"https://example.com/\"}'
curl.exe -s localhost:8090/api/runs/1/report
```

- **Crawler** (`connectors/website`): reads robots.txt first and obeys it (a 5xx robots.txt stops the crawl), one request at a time at `rate_per_second` (default 1, slower if the site asks with Crawl-delay), same host only, at most `max_pages` pages and `max_depth` hops. It refuses private and internal addresses unless `SWARM_CRAWL_ALLOW_PRIVATE=true`. Links are checked once each with HEAD (GET if HEAD is refused). Pages that answer 2xx become cells; pages more of the site links to are checked first.
- **JavaScript sites** (React, Vue, ...): with `render: auto` (the default), if the start page is an empty app shell, each crawl level is loaded in headless Chromium (one container per level, same sandbox as skills, images and fonts not downloaded) and links, headings and tags come from the rendered page. The crawler still decides what to load, so robots.txt, the rate limit and the same-host rule apply. `render: always` or `never` overrides it. Pages behind a login are not reached.
- **Skills:** `seo-tags` and `broken-links` are builtin. `lighthouse` and `axe` share one container image (`skills/browser`: Chromium, Lighthouse, axe-core, about 1.5 GB, built on first use). These two need network access to load the live page, and each bee runs one browser, so the mission uses 2 bees.
- **Report:** the same problem on many pages is one fix. Findings are grouped by skill and title (numbers ignored), then ranked by severity, by how many pages have the problem, then by how much the site links to those pages.
- **Queen:** gets a digest of each page (head tags, headings, visible text) instead of the raw HTML, and verifies up to 4 pages at once. The first call runs alone to learn the price of a call; after that, calls only run in parallel while they fit in the budget.

Known limits until Phase 7: hosts must be allowlisted by hand (there is no ownership check yet), and the browser skills' containers have normal network access, so a page could make them load internal addresses. Only scan sites you trust.

## How a run works

```
POST /api/runs ─► map job ─► scan job ─────────────► verify job ─► heal job ──────────► completed
                  cells +    N bees claim cells        queen: rules first,  fixer bees prepare
                  content    (FOR UPDATE SKIP LOCKED,  then the model,      bandages and fixes;
                  in storage highest demand first),    within the run budget policy applies the
                             run every skill                                safe ones, re-checks
approve (UI/API) ─► apply job: apply the change (or a person did) ─► re-check the cell ─► healed | not healed
```

- **River** runs each stage as a durable job; every stage is idempotent, so a crash or restart resumes where it stopped.
- **Skills** are builtin Go rules (`engine/skill/builtin.go`) or containers (`skills/<name>/skill.yaml`). A container skill gets `/in/cell.json` and `/in/<ref>` read-only and writes `/out/findings.json`; it runs as `nobody` with no network, no capabilities and memory/CPU/PID limits. A missing image is built from the skill's folder on first use.
- **The queen** rejects findings below the mission's `min_confidence`, merges duplicates, then (with `SWARM_LLM_PROVIDER=openai`) asks the queen model (default `gpt-5`, strict JSON-schema output) to confirm, reject or merge the rest. With no provider, an exhausted budget or a failed call, the rules verdicts stand.
- **Cost:** every skill run and LLM call is recorded (`skill_runs`, `llm_calls`); `runs.cost_usd` is the LLM spend and `budget.max_usd` caps it.

## Healing

Every confirmed finding gets a **fix**, and some also a **bandage** (temporary protection, e.g. hiding an empty section). Cells move `issue → bandaged → fix_ready → healed`; fixes move `proposed → approved → applied → healed | failed` (or `declined`).

| Finding (skill) | Action | Applied by | Prepared by |
|---|---|---|---|
| repeated word (`double-words`) | remove repeated word | engine | rules |
| TODO/FIXME left in text (`todo-marker`) | rewrite text | engine | bee model, rules as fallback |
| empty text (`empty-text`) | hide section (bandage), write text | engine | rules; you write the text |
| missing or weak meta description (`seo-tags`) | write meta description | you, on your site | bee model (a ready-to-paste tag) |
| other head tags (`seo-tags`) | edit page head | you | rules |
| anything else (broken links, Lighthouse, axe) | manual fix | you | rules (the skill's advice) |

- **Policy:** a mission lists actions under `policy.automatic`; everything else waits for approval. On top of that the engine only automates what it applies itself and what rules prepared: text written by a model, text you must write, and changes to your website always wait for you. Unknown action names are logged at startup.
- **Proof:** after a fix is applied, a bee runs the finding's skill again: on the cell's new content, or for a page on the page loaded again (same allowlist, robots.txt and private-address rules as the crawl; links are only re-checked for broken-link findings). Healed means the same problem (same skill and title, numbers aside) is gone; the result is stored with the fix and shown in the UI and report. "Not healed" keeps what the re-check still finds; you can re-check again after another change.
- **Order:** automatic fixes go first on a cell, so the others are prepared against the content they leave. If a cell's content changed after a fix was prepared (another fix landed first), a rules-made fix is redone; a model-written one goes back to you for approval.
- **Content:** the engine never edits the source. For list missions it keeps a working copy per cell (`cells/run_<id>/cell_<id>.fix<id>.txt`; the original stays where it was).
- **Cost:** model-written fixes use the bee model (`SWARM_BEE_MODEL`) and count against the run's budget; past it, fixes fall back to rules or ask you.
- **Limits (Phase 7 adds accounts):** the approval endpoints have no login yet, so keep the engine on localhost. There is no undo for an applied fix yet. The engine cannot change a website; those fixes are yours to apply.

## Live view

Open the web app, pick a mission and start a run; the page follows it live. Every run in the history opens the same view.

- **Events:** the engine publishes small events (`run`, `cell`, `cells`, `log`) with Postgres `pg_notify` inside the same transaction as the change, so a viewer never sees a change that was rolled back. The API holds one `LISTEN` connection and fans events out to each open stream.
- **Stream:** `GET /api/runs/{id}/events` sends a `snapshot` first (run, cells with finding counts, the last 200 log lines), then the events. A stream that falls 256 events behind, or loses the listener, is closed; the browser reconnects and gets a fresh snapshot, so nothing is lost for long.
- **Log:** lines are stored in `run_log`, so a page opened mid-run (or after) shows what happened before it connected.
- **After the run:** the stream stays open on finished runs, so approvals, re-checks and their results show up live.
- **Hive map:** Canvas 2D, one hex per cell in a spiral with the busiest cells in the middle. Click a cell for its findings; click a page chip in the fix list to jump to it.
- **Limits:** events are hints, not a record (a payload over ~7.9 KB is dropped and the next snapshot covers it). nginx serves `/api/` with buffering off and a 1-hour read timeout for the stream.

## Develop locally

Start only the database in Docker, then run the engine and web app on the host:

```powershell
docker compose up -d db
go run ./engine/cmd/engine      # reads .env, listens on :8090
cd web; npm install; npm run dev  # http://localhost:5174, proxies /api to :8090
```

Checks (the same ones CI runs):

```powershell
gofmt -l .; go vet ./...; go test ./...
cd web; npm run build
```

Integration tests need a database whose name ends in `_test` (it is wiped), and opt-in for Docker:

```powershell
docker compose exec db createdb -U swarm swarm_test
$env:SWARM_TEST_DATABASE_URL = "postgres://swarm:<password>@localhost:5442/swarm_test?sslmode=disable"
$env:SWARM_DOCKER_TESTS = "1"
go test -p 1 ./...
```

## Layout

```
engine/
  cmd/engine/  entrypoint
  config/      env + .env loading
  db/          connection, migrations (River + engine schema)
  storage/     Storage interface, LocalStorage
  mission/     mission YAML loader + JSON Schema
  skill/       skill contract, builtin rules (text + web), Docker runner
  llm/         provider interface, OpenAI provider, pricing (override with SWARM_MODEL_PRICES)
  queen/       verification (rules, then the queen model)
  store/       Postgres queries: runs, cells, findings, cost
  swarm/       River jobs (map, scan, verify, heal, apply), bees, re-checks, paced budget
  report/      ranked fix list with healing state; JSON and printable HTML
  events/      Postgres NOTIFY publisher and the hub that fans events out
  heal/        fix actions, policy decision, rules-made fixes, model-written text
api/           HTTP handlers, SSE live stream (live.go)
skills/        container skills: skill.yaml + Dockerfile (browser/ is a shared image for lighthouse and axe)
missions/      YAML mission definitions
connectors/    website crawler (Phase 2); sheets, store, github later
web/           React + TypeScript + Vite + Tailwind: runs page, live run view, hive map
data/          local files, gitignored (cells/, repos/, pages/, reports/)
```

## Storage

`engine/storage` defines the `Storage` interface (`Put`, `Get`, `Delete`, `List`)
with `LocalStorage` rooted at `SWARM_DATA_DIR`. The database stores keys like
`cells/run_1/00001.txt`, never disk paths. Keys are validated: no absolute
paths, `..`, backslashes or drive letters. Writes are atomic.
