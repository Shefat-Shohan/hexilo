# Swarm Platform: Project Plan

Draft v0.1 · 7 December 2026

---

## 1. Summary

One smart **queen** model coordinates many cheap **bees**. The queen plans, sets priorities, verifies findings and decides what happens next. Each bee does one small check on one small piece of work.

The same engine runs many **missions** (website health, catalog cleanup, code security and more). It shows the work live on a **hive map** and **heals** what it finds: a temporary bandage first, then a proper fix with proof that it worked. Low-risk fixes apply automatically; everything else waits for approval.

**Web and software first.** Physical swarms (devices, drones) come later and reuse the same engine and bee brains.

---

## 2. Core concepts

| Term | Meaning |
|---|---|
| **Hive** | The thing being worked on: a website, a store catalog, a code repo, a sheet |
| **Cell** | One small unit of work: a page, a product, a file, a row |
| **Bee** | A cheap worker that runs one skill on one cell |
| **Skill** | A single check or fix, packaged with a standard input and output |
| **Queen** | A strong AI model. Maps the hive, sets priorities, confirms or rejects findings, merges duplicates, decides healing, and can write new missions |
| **Mission** | A plug-in that describes the source, cell type, priorities, skills, healing and policy |
| **Demand** | The priority signal. Riskier or busier cells attract more bees |
| **Bandage** | Immediate, temporary protection while the real fix is prepared |
| **Fix** | The proper repair, delivered with a proof (a test or a re-check) |
| **Policy** | Rules for what heals automatically and what needs human approval |

---

## 3. Principles

1. **Engine general, missions specific.** A new use case is a new mission, never an engine change.
2. **Rules before AI.** Deterministic tools do most checks fast and almost free. AI bees only handle judgment calls.
3. **The queen verifies before a human sees anything.** False alarms destroy trust faster than missed issues.
4. **Every fix comes with proof.** A passing test or a clean re-check, or it is not "healed".
5. **Autonomy is earned.** Start with "find, fix, propose". Auto-apply only fix types that have proven safe.
6. **Customer code never runs on the engine host.** Always in a sandbox.
7. **Know the cost of every run.** Token and compute cost per run, per mission, per customer.
8. **Only work on what the customer owns or is authorised for.** Verify ownership before any scan.

---

## 4. How a run works

1. **Connect** a source through a connector (website URL, store, sheet, repo).
2. **Map:** the queen splits the hive into cells and assigns demand.
3. **Scan:** bees claim cells (a database row lock), run their skills, and report findings.
4. **Verify:** the queen confirms, rejects or merges each finding.
5. **Bandage:** applied right away if the mission defines one and policy allows.
6. **Fix:** a fixer bee prepares the fix plus its proof.
7. **Policy:** low-risk fixes apply automatically; others wait for approval.
8. **Re-check:** a bee re-checks the cell; it is marked healed and the report updates.

**Cell states:**

| From | To | When |
|---|---|---|
| pending | scanning | a bee claims it |
| scanning | clean / suspected / error | every skill ran; findings make it suspected; all skills failing makes it error |
| suspected | issue | the queen confirmed at least one finding |
| suspected | clean | every finding was rejected (false alarm) or merged away |
| issue | bandaged → fix ready → healed | bandage applied; a fix waits for approval; every fix passed its re-check |

**Finding states:** suspected → confirmed, rejected (false alarm) or merged (duplicate of another finding).

**Demand:** a mission's `priority` names a numeric field in each cell's context (e.g. traffic or sales). Bees always claim the highest-demand pending cell first.

---

## 5. Missions

### Launch missions

**Website health**
- Cells: pages
- Checks: broken links, slow pages, missing or weak SEO tags, mobile layout problems, accessibility issues
- Healing: prioritised fix list; direct edits where the site's CMS allows

**Catalog cleanup**
- Cells: products
- Checks: missing price or photo, wrong category, duplicate listings, weak descriptions
- Healing: corrections and rewrites, with approval for anything customer-facing

### Next

**Code security**
- Cells: files and endpoints
- Checks: missing login or admin checks, users reaching other users' data, hard-coded secrets, injection risks, unsafe uploads, missing rate limits, leaked error details, outdated packages
- Healing: bandage (gateway rule, key rotation, rate limit), then a fix pull request with a proof test

### Later

- **Data quality:** rows in a sheet or database (duplicates, typos, invalid phone numbers)
- **Document review:** clauses in contracts or policies (risky terms, missing sections, expired dates)
- **Brand consistency:** posts and site copy (tone, spelling, outdated prices)

### Other modes on the same engine (later)

- **Data explorer:** each bee is one real record; the swarm rearranges when you ask questions
- **Solver:** routes and schedules through swarm optimisation, described in plain language
- **What-if simulators:** building power planner, evacuation, crowd flow

---

## 6. Mission definition format

Missions are YAML files in `missions/`, validated against `engine/mission/schema.json`, then checked against the installed skills.

```yaml
mission: catalog-cleanup
source:
  type: store                  # Phase 1 supports `list` (inline cells); store, website, sheet and repo connectors come later
cell: product
priority: sales_last_30_days   # numeric context field; busy products get bees first
skills: [missing-price-or-photo, wrong-category, duplicate-listing, weak-description]
bees: 8                        # concurrent bees per run
budget:
  max_usd: 2.00                # LLM spend cap per run, checked before each call
verify:
  mode: queen                  # queen | rules | none
  min_confidence: 0.5          # below this the rules pass rejects a finding as a false alarm
heal:
  bandage: hide listing if price is missing
  fix: correct category, rewrite description
policy:
  automatic: [correct category]
  ask_me: [rewrite description, hide listing]
```

See `missions/dummy-text.yaml` for a complete, runnable example.

**Queen-written missions:** a user describes a goal in plain language ("make sure all my product listings are complete and look professional"). The queen drafts the mission, the user adjusts it, and the swarm runs it.

---

## 7. Skill contract

Every skill follows one contract, whatever language it is written in.

**Input:** one cell

```json
{ "cell_id": "c_123", "type": "page", "ref": "pages/run_42/c_123.html", "context": { "url": "https://example.com/about" } }
```

**Output:** zero or more findings

```json
{ "skill": "broken-links", "severity": "medium", "title": "3 links on this page return 404",
  "evidence": ["/old-offer", "/blog/2023", "/team"], "suggested_fix": "Remove or redirect these links", "confidence": 0.97 }
```

**Packaging rules**
- Each skill is a container
- Input folder mounted read-only, plus one writable output folder
- Hard timeout per cell
- No network access unless the skill declares that it needs it

---

## 8. Tech stack

| Layer | Choice | Why |
|---|---|---|
| Engine (queen loop, scheduler, bees) | **Go** | Goroutines run thousands of bees cheaply; one binary; low hosting cost; team already knows it |
| Work queue and cell claiming | **PostgreSQL + River** | A bee claiming a cell is a row lock (`SELECT … FOR UPDATE SKIP LOCKED`); no extra infrastructure |
| Messaging (later) | **NATS** | Only when bees run across many machines |
| Database | **PostgreSQL + pgvector** | Missions, runs, findings, customers; similarity search for code and products |
| File storage | **Local disk now**, S3-compatible (e.g. Cloudflare R2) later | Behind a storage interface, so the switch is a config change |
| AI layer | **Own thin provider interface** | Any LLM; strong model for the queen, cheap model for bees; structured JSON outputs; prompt caching and batch processing for cost |
| Bee skills | **Containers with one contract** | Reuse proven tools: Semgrep, gitleaks, OSV-Scanner (code); Lighthouse, axe-core, Playwright (websites) |
| Sandbox | **Docker first**, Firecracker microVMs or a hosted sandbox (e.g. E2B) later | Run customers' code and tests safely |
| Frontend | **React + TypeScript + Vite, Tailwind** | Team already knows it |
| Hive map | **Canvas 2D → PixiJS → WebGPU** | Move up only as bee counts grow |
| Live updates | **Server-Sent Events or WebSockets from Go** | Live map and log |
| Connectors | **Website crawler, Google Sheets API, WooCommerce/Shopify APIs, GitHub App** | Sources for the first missions |
| Hosting | **Docker Compose on one machine** | Kubernetes only when truly needed |
| Monitoring | **OpenTelemetry + Grafana**, plus token cost per run | Needed to price missions |
| Payments | **SSLCommerz or bKash locally; Paddle or Lemon Squeezy internationally** | Confirm Stripe availability for Bangladeshi businesses before relying on it |
| Learned bee brains (later) | **Python + PyTorch, exported to ONNX** | Training happens offline; the trained brain runs in the Go engine or a GPU shader |

---

## 9. Storage (local first)

### Interface

```go
type Storage interface {
    Put(ctx context.Context, key string, r io.Reader) error
    Get(ctx context.Context, key string) (io.ReadCloser, error)
    Delete(ctx context.Context, key string) error
    List(ctx context.Context, prefix string) ([]string, error)
}
// LocalStorage now (a root folder), S3Storage later. Nothing else changes.
```

### Layout

```
data/
  repos/<run-id>/     # cloned repos, deleted after each run
  pages/<run-id>/     # crawled website pages
  reports/<run-id>/   # findings, fix diffs, exported reports
```

### Rules

- **Store keys, not paths.** The database holds `reports/<run-id>/summary.json`, never a full disk path.
- **Keep `data/` out of the code repo** (or in `.gitignore`).
- **Clean up:** delete cloned repos after each run; keep reports.
- **Back up nightly:** copy `data/` and dump Postgres to another drive (restic is a good free tool).
- **Skills see only their run folder** (read-only) plus their own output folder.
- **Encrypt the disk** (BitLocker, FileVault or LUKS); customer code and data will live on it.
- **Move to R2/S3** when the engine runs on more than one machine, or when backups become a chore.

---

## 10. Repo layout

```
swarm/
  engine/      # queen loop, scheduler, policy (Go)
  skills/      # one folder per bee skill, each a container
  missions/    # YAML mission definitions
  connectors/  # website, sheets, store, github
  api/         # HTTP + live updates (Go)
  web/         # React app with the hive map
  data/        # local files (gitignored)
```

---

## 11. Roadmap

Time estimates to be set with the team.

### Phase 0: Setup
- [x] Repo, folder layout, config, `.env` handling
- [x] Docker Compose: engine, Postgres, web shell
- [x] Storage interface with `LocalStorage`
- [x] Basic CI (build, lint, tests)

**Done when:** `docker compose up` starts the engine, database and an empty web app.

### Phase 1: Engine core
- [x] Data model: hives, cells, runs, findings, missions
- [x] Mission loader (YAML + schema validation)
- [x] Scheduler with River; cell claiming via `SKIP LOCKED`
- [x] Skill runner (containers, mounts, timeouts)
- [x] LLM provider interface; queen verify step (confirm, reject, merge)
- [x] Cost tracking per run, with a per-run budget cap

**Done when:** a dummy mission runs end to end on a list of cells and stores verified findings.

### Phase 2: Mission 1, website health
- [x] Polite crawler (respects robots.txt and rate limits)
- [x] Skills: broken links, Lighthouse (speed, SEO), axe-core (accessibility), SEO tags
- [x] Queen verification, merging and ranking
- [x] Report data (JSON)

**Done when:** a scan of a real site you own produces findings with no obvious false alarms.
*(Met 2026-12-07 on portal.stage.equidesk.io: 7 findings, all checked against the live server, no false alarms. JavaScript-built sites are now rendered in a browser while crawling; a rendered rescan reached /login too and confirmed 16 findings, none rejected.)*

### Phase 3: Hive map UI
- [x] React app with live updates (SSE)
- [x] Hive map (Canvas 2D), log, metric cards, finding cards
- [x] Run history

**Done when:** you can watch a run live and open any finding.
*(Met 2026-12-07: a website-health run on portal.stage.equidesk.io was watched live from start to finish (bees moving across the map, cells turning red with counts, log and metrics updating), then each cell opened to its findings with evidence and the queen's reason, and the fix list links back to the cells. Events travel through Postgres NOTIFY; log lines are stored, so a page opened mid-run or later still shows the whole story.)*

### Phase 4: Healing and policy
- [x] Bandage and fix flow, with proof and re-check
- [x] Policy engine (automatic vs approval, per fix type)
- [x] Approval UI ("Approve fix", "Approve all")
- [x] Report export (HTML or PDF)

**Done when:** a finding moves from found → fix ready → approved → healed, confirmed by a re-check.
*(Met 2026-12-07 on the dummy-text mission: the TODO on "pricing" was found, the queen confirmed it, a bee model prepared the rewrite (fix ready), it was approved in the web app, applied, and the todo-marker skill re-ran on the new text and no longer found it (healed, proof stored). In the same run policy healed two repeated words on its own, a bandage hid the empty "careers" section until text was written and approved, then came off. On the staging website a re-check after "I applied it" loaded the page again and, since nothing had changed, honestly reported "not healed". Report export is a printable HTML page; PDF is the browser's "Save as PDF".)*

### Phase 5: Mission 2 (catalog cleanup) and queen-written missions
- [ ] Connectors: Google Sheets, WooCommerce/Shopify
- [ ] Catalog skills; rewrites with approval
- [ ] Queen drafts mission YAML from a plain-language goal

**Done when:** a user describes a goal in plain language and gets a working mission.

### Phase 6: Mission 3, code security
- [ ] GitHub App (read repo, open pull requests)
- [ ] Docker sandbox for customer code
- [ ] Skills: Semgrep, gitleaks, OSV-Scanner, plus AI bees for access-control logic
- [ ] Fix pull requests with proof tests

**Done when:** on a sample repo with planted issues, it finds them and opens pull requests that pass tests.

### Phase 7: Productise
- [ ] Accounts and teams
- [ ] Ownership verification (domains, repos, stores)
- [ ] Billing (local and international) and usage limits per plan
- [ ] Onboarding and one landing page per mission

**Done when:** an outside customer can sign up, connect a source, run a mission and pay.

### Later
- Files to R2/S3; NATS for multi-machine bees
- WebGPU hive map for very large runs
- Data explorer, solver and simulator modes
- Learned bee brains trained in simulation
- Physical swarms (smart devices first, custom hardware later)

---

## 12. Go-to-market

- **Lead with one or two missions**, not "it does everything". Website health and catalog cleanup first.
- **First customers:** existing website clients and merchants. Offer "your site checks and repairs itself" as a monthly add-on.
- **The live hive map is the demo and the report.** Non-technical buyers understand red turning green.
- **Pricing:** open decision; base it on measured cost per run.

---

## 13. Risks and mitigations

| Risk | Mitigation |
|---|---|
| False alarms | Queen verification, rules first, a "mark as false alarm" feedback loop |
| Bad fixes | Proof tests, human approval, automatic only for proven-safe fix types, easy rollback |
| AI cost | Rules first, cheap bees, prompt caching, batch processing, cost limits per run |
| Customer code and data security | Sandbox, no secrets inside containers, disk encryption, delete snapshots after runs |
| Scanning something the customer doesn't own | Ownership verification, rate limits, polite crawling |
| Scope creep ("does everything") | Engine general, launch with one or two missions |
| Local storage is a single point of failure | Nightly backups; move to cloud storage when multi-machine |

---

## 14. Open decisions

- [ ] Product name
- [ ] First mission: website health or catalog cleanup
- [ ] Which models for the queen and the bees
- [ ] Pricing model
- [ ] Payment providers (confirm Stripe availability; SSLCommerz/bKash locally; Paddle/Lemon Squeezy internationally)
- [ ] Hosting once the project moves off a single local machine

---

## 15. Not doing now

- Microservices, Kafka, Kubernetes
- Heavy agent frameworks
- Training learned bee brains
- Million-bee WebGPU visuals
- Physical hardware

---

## 16. Prototypes so far (simulated, built in chat)

1. **Swarm image formation:** 16,000 units assemble a website mockup, text or an uploaded image, and repair themselves when disturbed.
2. **Pixel-perfect swarm:** one unit per pixel (230,400 units); a live counter verifies an exact match with the target.
3. **Queen broadcast with local-brain bees:** no bee is told its spot; bees follow a demand signal, claim free cells, and react to broadcast commands (wave, pulse the button).
4. **Self-healing code hive map:** scout bees scan a sample codebase, the queen confirms or rejects findings, bandages go on, fixer bees prepare fixes, and approval heals them.
