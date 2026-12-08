# Swarm

One smart queen model coordinates many cheap bees that check and heal a hive
(a website, a catalog, a repo). See [Swarm Platform Plan.md](Swarm%20Platform%20Plan.md) (v0.3; v0.2 is kept as [Swarm Platform Plan v0.2.md](Swarm%20Platform%20Plan%20v0.2.md)).

**Status:** Phase 6 (code security) built, local repositories only. A
`code-security` run checks a git repository for injection, leaked secrets,
vulnerable dependencies and broken access control, and turns each confirmed
finding into a fix branch proven by a test (see [Code security](#code-security)).
Phase 5 was skipped for now.

Phase 4 (healing and policy): after verifying, fixer bees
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
| Test sites (website-health test set) | http://localhost:8101 to :8111 (see [testsets](testsets/README.md)) |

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

- **Crawler** (`connectors/website`): reads robots.txt first and obeys it (a 5xx robots.txt stops the crawl), one request at a time at `rate_per_second` (default 1, slower if the site asks with Crawl-delay), same host only, at most `max_pages` pages and `max_depth` hops. It refuses private and internal addresses unless `SWARM_CRAWL_ALLOW_PRIVATE=true`. Links, `<img>` sources and the canonical URL are checked once each with HEAD (GET if HEAD is refused), following up to 5 redirects so the final answer counts and the hops are recorded. An image whose size the server does not send is downloaded (up to 5 MB) to measure it. It reads the sitemaps robots.txt names (or `/sitemap.xml`), follows sitemap index files and gzipped sitemaps on the same host, crawls listed pages no link reaches, and records every listed URL that fails, redirects or is blocked by robots.txt. After the crawl, pages that share a title or meta description are marked as duplicates. Pages that answer 2xx become cells; pages more of the site links to are checked first.
- **JavaScript sites** (React, Vue, ...): with `render: auto` (the default), if the start page is an empty app shell, each crawl level is loaded in headless Chromium (one container per level, same sandbox as skills, images and fonts not downloaded) and links, headings and tags come from the rendered page. The crawler still decides what to load, so robots.txt, the rate limit and the same-host rule apply. `render: always` or `never` overrides it. Pages behind a login are not reached.
- **Skills:** builtin rules read the page HTML or what the crawler recorded: `seo-tags` (title, meta description, viewport, h1, noindex except on pages kept out of search on purpose such as carts, checkouts and log-in, duplicate titles and descriptions across the site, broken canonical URL), `headings` (skipped levels, empty headings), `images` (images that fail to load, images over 500 KB), `broken-links`, `redirect-chains` (internal links that take 2 or more redirects), `speed` (time to first byte over 0.8 s, downloads over 3 s, HTML plus images over 3 MB), `https` (pages on plain HTTP, except local and test hosts; http:// scripts, styles, frames, media and forms on HTTPS pages) and `ssl` (a refused, expired or soon-expiring certificate, TLS 1.0 or 1.1; checked on the start page). Two site-wide files get a cell of their own, and only their skills run on them: `sitemap` (no sitemap, sitemap files that cannot be read, listed URLs that fail, redirect, are blocked by robots.txt or are on another host) and `robots-txt` (blocking the whole site or Googlebot, blocking stylesheets or scripts Google needs to render pages, lines crawlers ignore, rules outside a User-agent group, no Sitemap line, a long Crawl-delay, a file over 500 KB). `seo-tags` reads noindex from the robots meta tag, a `googlebot` meta tag and the `X-Robots-Tag` header. Missing alt text is left to axe. `lighthouse` and `axe` share one container image (`skills/browser`: Chromium, Lighthouse, axe-core, about 1.5 GB, built on first use). These two need network access to load the live page, and each bee runs one browser, so the mission uses 2 bees.
- **AI bees** (`engine/aiskill/website.go`, bee model, spending the run budget). Each one first checks for free whether a page needs a model at all, so most pages cost nothing: `title-match` (the title or meta description names something the page is not about; pages with 50 words or more), `thin-content` (pages under 250 words of main text, or whose text is at least 80% the same as another page: the crawler keeps a MinHash of each page and the bee compares it again with the page as it is now, so a re-check sees a rewrite; the model decides whether a short page is short by design, like a contact or log-in page), `alt-text` (vision: up to 4 images per page with no alt attribute or junk alt such as a file name or "image"; it downloads them under the crawler's guard and writes ready-to-paste alt text, empty for decorative images) and `rewrites` (ready-to-paste title, meta description and h1 for pages whose current ones are missing, out of range, duplicated or, for h1, not exactly one). Text from the page is treated as data: the prompts say to ignore instructions in it, and answers map to fixed finding titles.
- **Report:** the same problem on many pages is one fix. Findings are grouped by skill and title (numbers ignored), then ranked by severity, by how many pages have the problem, then by how much the site links to those pages.
- **Queen:** gets a digest of each page (head tags, headings, visible text) instead of the raw HTML, and verifies up to 4 pages at once. The first call runs alone to learn the price of a call; after that, calls only run in parallel while they fit in the budget.

Known limits until Phase 7: hosts must be allowlisted by hand (there is no ownership check yet), and the browser skills' containers have normal network access, so a page could make them load internal addresses. Only scan sites you trust.

### Code security

Only repositories inside `SWARM_REPO_ROOTS` (default `./samples`; in Docker the
folder `SWARM_REPOS_DIR`, default `./samples`, is mounted at `/repos`). A sample
with planted issues is in [samples/vulnerable-api](samples/vulnerable-api).

```powershell
curl.exe -s -X POST localhost:8090/api/runs -H "content-type: application/json" -d '{\"mission\":\"code-security\",\"repo\":\"vulnerable-api\"}'
```

- **Map** (`connectors/repo`): clones the repository (git hooks off), lists code, manifest and config files (skipping `node_modules`, `vendor`, build output, binaries and files over 512 KB), stores them, and deletes the clone. Each file is a cell; request handlers, SQL, secrets and lockfiles are checked first.
- **Skills** (one image, `skills/codescan`, built on first use): `semgrep` with Swarm's own offline rules (SQL and shell commands built from strings, eval), `gitleaks` (values are redacted before they leave the container), `osv-scanner` on lockfiles (the only one with network: it asks osv.dev about package names and versions). `paths:` in a skill.yaml limits a skill to matching files.
- **AI bee:** `access-control` (`engine/aiskill`) sends each file that handles requests to the bee model and asks only about missing ownership, login or permission checks. It spends the run's budget; past the budget the file is marked "not checked", never "clean".
- **Fixes:**

  | Finding | Action | How it is proven |
  |---|---|---|
  | injection, access control, secret in code | fix code | the queen model writes the change and a new test; the test must fail on the current code and the whole suite must pass with the change (2 attempts, with the failure fed back) |
  | vulnerable package (npm) | upgrade dependency | `npm install pkg@fixed --package-lock-only --ignore-scripts`; the suite must pass |
  | leaked secret | rotate secret (bandage) | only you can do it, where the secret is issued; you confirm it |

- **Sandbox** (`engine/swarm/sandbox.go`): the repo's tests run in a throwaway container (`test_image`, default `node:22-bookworm-slim`) as `nobody`, with no network (npm metadata only for upgrades), no capabilities and memory/CPU/PID limits; the repo is copied in read-only and run from a private copy. The engine never runs customer code itself.
- **Approve · create branch:** the change is checked out again at the scanned commit, the suite runs once more on exactly that change, and it is committed to `swarm/fix-<id>-<title>` and pushed into the source repository. Your checked-out branch and working tree are not touched. Then the finding's skill re-checks the changed file: healed only if the problem is gone.
- **Not proven:** without a model, a test command, or a passing test, the change is offered as a suggestion: apply it yourself, then "I applied it · re-check" reads the file from your working tree.
- **Limits:** local repositories only (no GitHub App yet, so "pull requests" are branches); npm is the only package manager the upgrade action knows; each fix branch starts from the scanned commit, so two fixes to one file may need a merge.

### Image to website

Upload a design image of a landing page (PNG or JPEG, 320–2400 px wide) on the
start form, or use a sample from [samples/designs](samples/designs) (`coffee.png`,
`saas.png`, `portfolio.png`; their HTML sources are in `samples/designs/src`).
Needs a model and Docker (the page is rendered with the browser skill image).

```powershell
curl.exe -s -X POST localhost:8090/api/runs -H "content-type: application/json" -d '{\"mission\":\"image-to-website\",\"image\":\"designs/saas.png\",\"instructions\":\"A landing page for a SaaS product\"}'
```

The API also takes the image itself: `"image_base64"` (a data URL or plain base64).

- **Map:** the queen's model reads the image: title, description, colours, fonts (the closest of the fonts the renderer has), and the page's horizontal sections with their text. The engine then checks her against the pixels: each section edge moves to the real edge in the image, each section's background, colours, content box and layout (rows, blocks side by side, text lines with font-size ranges) are measured, and her colour tokens snap to colours that are really there. Each section is a cell; real pictures (photos, illustrations) are cut out as assets.
- **Build:** builder bees (bee model, with vision) write one section each, as HTML and CSS, from the section's crop and the measurements. Their output is cleaned (`engine/design/sanitize.go`): no scripts, frames, event handlers, or files from other sites; CSS is scoped to the section.
- **Check and fix:** the engine assembles the page, renders it offline in a browser (`skills/browser/shot.mjs`, no network) and scores each section against the design (structure and colour similarity plus height, 0–100%). Sections under the target (`match_target`, 85% in the mission) go round again with notes: exact ones from the pixels ("row 2, block 1 spans x 120–400; in the design x 80–435"; "block 1 has 2 lines; the design has 1") and a diff bee's. A section still more than 5 points off is rebuilt by the queen's model. Each section keeps its best round; after `max_rounds`, sections still under the target become "visual-match" findings.
- **Health check:** the finished page runs axe (accessibility) in the same browser, plus the mission's page skills (`seo-tags`). Findings go to verify like any other run.
- **Result:** the run page shows the design next to the latest render, each section's crop, render, score by round and notes, the live page (served with a sandbox CSP), and **Download zip** (`index.html`, `styles.css`, `tokens.css`, `assets/`).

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
- **Skills** are builtin Go rules (`engine/skill/builtin.go`) or containers (`skills/<name>/skill.yaml`). A container skill runs as a **long-running worker**: each bee starts one container per skill the first time it needs it and sends it every cell it claims in that run, one JSON line per cell on stdin (`{"id", "cell", "content"}`), with the answer on stdout as a line starting `@swarm ` (`{"id", "findings"}` or `{"id", "error"}`). See `engine/skill/worker.go`. Workers run as `nobody` with no network (unless the skill declares it), no capabilities and memory/CPU/PID limits. They belong to one bee in one run, so they only see that run's cells. A worker is replaced after a timeout, a crash or 200 cells, and stopped when the bee finishes. The browser workers keep Chromium open between cells (axe uses a fresh browser context per page). codescan empties its scan folder before every cell. A missing image is built from the skill's folder on first use.
- **The queen** rejects findings below the mission's `min_confidence`, merges duplicates, then (with `SWARM_LLM_PROVIDER=openai`) asks the queen model (default `gpt-5`, strict JSON-schema output) to confirm, reject or merge the rest. With no provider, an exhausted budget or a failed call, the rules verdicts stand.
- **Cost:** every skill run and LLM call is recorded (`skill_runs`, `llm_calls`); `runs.cost_usd` is the LLM spend and `budget.max_usd` caps it.

## The queen's broadcast, escalation and chat

Every run has a **broadcast**: the queen's instructions to every bee (goal, rules, priorities, report language `en` or `bn`, `escalate_below`, ignore filters). It is versioned; a bee reads the latest version each time it claims a cell, and every report records the version it was made under.

- **Version 1** is written after the map: the mission's `broadcast:` seed, which the queen completes with her own rules (with no model, the seed alone).
- **Re-broadcast:** a person (chat proposal or `POST /api/runs/{id}/broadcasts`), or the queen herself at 30% and 60% of the scan, when the reports so far show noise or a gap. The queen cannot ignore high or critical reports on her own. A new version takes effect on the next cell a bee claims.
- **Rule bees** (tools) cannot read instructions, so the broadcast acts on their reports: an ignore filter stores a matching report as rejected ("Ignored by broadcast v2"), so it stays visible. **Model bees** read the broadcast as text: role-card skills (`runner: model`, e.g. `skills/text-clarity/skill.yaml`) and the access-control bee.
- **"Not sure":** a rule report below `escalate_below` goes to the bee model, and up to the queen if the bee model cannot tell either: reported, dismissed, or unresolved (kept for verification). A model bee that answers "unsure" hands its cell to the queen, who does its job. Escalations show in the cell panel and in `GET /api/runs/{id}/escalations`.
- **Chat:** `POST /api/runs/{id}/chat` `{"text": "...", "cell_id": 12}` (the cell is optional). The queen answers in the asker's language (English or Bangla) from the run's counts, reports, broadcast, log and the cell, and may propose a broadcast change; "Send to the swarm" (or `POST /api/runs/{id}/broadcasts {"chat_message_id": 3}`) makes it the next version. Chat cost is recorded on the run but never refused by its budget.
- **Demo:** `missions/writing-check.yaml` (40 help-center texts, the `double-words` rule and the `text-clarity` role card). While it runs, ask the queen "skip the repeated-word reports" or "রিপোর্টগুলো বাংলায় লেখো" and send her proposal: the following cells are reported under the new version.

## Healing

Every confirmed finding gets a **fix**, and some also a **bandage** (temporary protection, e.g. hiding an empty section). Cells move `issue → bandaged → fix_ready → healed`; fixes move `proposed → approved → applied → healed | failed` (or `declined`).

| Finding (skill) | Action | Applied by | Prepared by |
|---|---|---|---|
| repeated word (`double-words`) | remove repeated word | engine | rules |
| TODO/FIXME left in text (`todo-marker`) | rewrite text | engine | bee model, rules as fallback |
| empty text (`empty-text`) | hide section (bandage), write text | engine | rules; you write the text |
| missing or weak meta description (`seo-tags`) | write meta description | you, on your site | bee model (a ready-to-paste tag) |
| other head tags (`seo-tags`) | edit page head | you | rules |
| anything else (broken links, headings, images, redirect chains, speed, HTTPS, certificate, sitemap, robots.txt, Lighthouse, axe, AI bees) | manual fix, with a fix pack | you | rules (and the bee model for a title or h1) |
| code issue (`semgrep`, `access-control`, `gitleaks`) | fix code | engine, as a new branch | queen model, proven by a test in the sandbox |
| vulnerable package (`osv-scanner`) | upgrade dependency | engine, as a new branch | rules (npm), proven by the test suite |
| leaked secret (`gitleaks`) | rotate secret (bandage) | you | rules |

- **Fix packs** (`engine/fixpack`, website missions): every website fix carries a pack with what the owner or their developer needs on any site. HTML to paste (a new title, description or h1, the noindex tag to delete, h1s to turn into h2s, heading levels, links pointed at the live page, https:// addresses, alt text and rewrites from the AI bees, a canonical link for near-duplicates); files to download (optimised images, re-encoded and scaled to twice the shown width, plus WebP copies from `cwebp`; a corrected robots.txt with typos fixed, orphan rules grouped, blocked stylesheets and scripts allowed and a Sitemap line; a corrected sitemap.xml without broken, blocked or off-site URLs, with redirects replaced and missing live pages added); Apache and Nginx rules (one-step redirects to the closest live page or the final address, HTTPS and HSTS, compression, browser caching, TLS 1.2+, removing an X-Robots-Tag header); and a drafted message to the host for what only the host can fix (a slow or failing server, certificates, TLS, turning on HTTPS). Every pack has steps. All of it is built by rules, free; only a new title or h1 uses the bee model. Files download from `GET /api/fixes/{id}/files/{name}`; the live view and `report.html` show the packs.
- **Policy:** a mission lists actions under `policy.automatic`; everything else waits for approval. On top of that the engine only automates what it applies itself and what rules prepared: text written by a model, text you must write, and changes to your website always wait for you. Unknown action names are logged at startup.
- **Proof:** after a fix is applied, a bee runs the finding's skill again: on the cell's new content, or for a page on the page loaded again (same allowlist, robots.txt and private-address rules as the crawl; links are only re-checked for broken-link findings). Healed means the same problem (same skill and title, numbers aside) is gone; the result is stored with the fix and shown in the UI and report. "Not healed" keeps what the re-check still finds; you can re-check again after another change.
- **Order:** automatic fixes go first on a cell, so the others are prepared against the content they leave. If a cell's content changed after a fix was prepared (another fix landed first), a rules-made fix is redone; a model-written one goes back to you for approval.
- **Content:** the engine never edits the source. For list missions it keeps a working copy per cell (`cells/run_<id>/cell_<id>.fix<id>.txt`; the original stays where it was).
- **Cost:** model-written fixes use the bee model (`SWARM_BEE_MODEL`) and count against the run's budget; past it, fixes fall back to rules or ask you.
- **Limits (Phase 7 adds accounts):** the approval endpoints have no login yet, so keep the engine on localhost. There is no undo for an applied fix yet. The engine cannot change a website; those fixes are yours to apply.

## Live view

Open the web app, pick a mission and start a run; the page follows it live. Every run in the history opens the same view.

- **Events:** the engine publishes small events (`run`, `cell`, `cells`, `log`, `fix`, `broadcast`, `chat`) with Postgres `pg_notify` inside the same transaction as the change, so a viewer never sees a change that was rolled back. The API holds one `LISTEN` connection and fans events out to each open stream.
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

Skill images (`swarm-skill-<name>:dev`) are built from their folder only when they are missing. After changing files in a skill folder (for example `skills/browser/shot.mjs`), rebuild its image:

```powershell
docker build -t swarm-skill-browser:dev skills/browser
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
  testset/     test-set answer keys and scoring (cmd/score runs it)
  events/      Postgres NOTIFY publisher and the hub that fans events out
  heal/        fix actions, policy decision, rules-made fixes, model-written text
  aiskill/     AI bee skills (access-control, website AI bees), spending the run budget
  fixpack/     website fix packs: HTML, optimised files, server rules, host messages
api/           HTTP handlers, SSE live stream (live.go)
skills/        container skills: skill.yaml + Dockerfile (browser/ is a shared image for lighthouse and axe)
missions/      YAML mission definitions
connectors/    website crawler (Phase 2), git repositories (Phase 6); sheets, store later
samples/       vulnerable-api: a sample repo with planted issues (its own git repo)
testsets/      test sets with answer keys (website-health: 11 seeded sites, served by docker compose)
web/           React + TypeScript + Vite + Tailwind: runs page, live run view, hive map
data/          local files, gitignored (cells/, repos/, pages/, reports/)
```

## Storage

`engine/storage` defines the `Storage` interface (`Put`, `Get`, `Delete`, `List`)
with `LocalStorage` rooted at `SWARM_DATA_DIR`. The database stores keys like
`cells/run_1/00001.txt`, never disk paths. Keys are validated: no absolute
paths, `..`, backslashes or drive letters. Writes are atomic.
