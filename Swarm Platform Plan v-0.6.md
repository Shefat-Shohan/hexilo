# Swarm Platform: Project Plan

Draft v0.6 · 7 December 2026

**Changes in v0.6 (after the red-team review):**
- **Narrow v1:** Mission 1 (website health and SEO), the live report, fix packs and queen chat. Everything else moves into later stages, each with a gate.
- **Engine extraction moves to Stage 2.** v1 runs on a thin engine. The general mission plug-in engine is pulled out when Mission 2 starts and the shared parts are known.
- **Measurable quality:** test sets and metrics for every mission. Every "done when" is now a number.
- **New Security section:** untrusted content (prompt injection), login tokens, customer isolation, abuse.
- **Hosting before Phase 3:** local only for Phases 0–2.
- **Healing order:** a WordPress plugin is the first healing path. Edge healing for other sites comes later.
- **Anti-cheat rules and a combined score** for image to website.
- **A plain-code analytics layer** under exit stories. AI explains patterns; it never produces the numbers.
- **3D is optional,** behind its own gate.
- **Live reports are private by default.**
- **Technical fixes:** long-running skill workers instead of a container per cell; Go plus TypeScript for v1 (PHP only for the WordPress plugin, Python only if 3D happens).

**Earlier versions:** v0.1 first plan · v0.2 general websites first, the bee's little brain, image to website · v0.3 3D modeling · v0.4 SEO guard and exit stories · v0.5 live report first, healing only with permission.

---

## 1. At a glance

One smart **queen** model coordinates many cheap **bees**. The queen understands the goal, writes the instructions, checks the bees' work and explains results in plain language. Each bee has a **little brain**: it knows one job, sees only its own small piece of the work, and follows the queen's instructions.

| Stage | What gets built | Phases | Starts when |
|---|---|---|---|
| **1 · v1** | Website health and SEO, live report, fix packs, queen chat | 0–3 | Now |
| **2** | Engine extraction, then image to website | 4–6 | Gate 1 passed |
| **3** | Healing with permission (WordPress plugin) and the always-on guard | 7–8 | Gate 2 passed |
| **4** | Visitor understanding (exit stories) | 9–11 | Gate 3 passed |
| **5** | Edge healing for non-WordPress sites | 12 | Gate 4 passed |
| **6** | 3D modeling (optional) | 13–14 | Gate 5 passed, and a clear use case exists |

**Gates are real decisions.** If a stage misses its targets, fix it or pause it. Don't carry weak work into the next stage. Gates are defined in the Roadmap (section 16).

---

## 2. Core concepts

| Term | Meaning |
|---|---|
| **Hive** | What the swarm works on: a website, a design image, a site's visitors, an object |
| **Cell** | One small unit of work: a page, a section of a design, a visit, a part |
| **Bee** | A cheap worker with a little brain that does one job on one cell |
| **Role card** | A bee's fixed job description: what it does, what it outputs, examples |
| **Broadcast** | The queen's current instructions to every bee in a run: goal, rules, priorities |
| **Board** | The shared database tables: cells, claims, reports, findings |
| **Queen** | A strong AI model. Maps the hive, writes the broadcast, verifies, groups, explains, chats |
| **Finding** | A verified problem, with evidence, why it matters and how to fix it |
| **Fix pack** | Ready-to-use fixes for any website: code snippets, optimised files, server rules, a message to the host |
| **Heal** | A fix applied to a live site, only with the owner's permission, always undoable |
| **Permission mode** | Report only (default), ask each time, or pre-approved fix types |
| **Last known good** | A saved snapshot of a page's SEO-critical state, used to detect and undo damage |
| **Exit story** | A plain-language summary of one visit: what the visitor wanted and why they left |
| **Test set** | Sites, designs or sessions with known answers, used to measure quality |

---

## 3. Principles

1. **Narrow first.** One mission done well beats five done badly.
2. **Measure everything.** Every mission has a test set and targets. No feature ships without a number.
3. **Rules before AI.** Plain code does what plain code can do. AI handles judgement and explanation.
4. **AI never produces the numbers.** Counts, scores and funnels come from code. AI explains them.
5. **Little brains, clear instructions.** Bees know one job and see one cell. The big picture lives in the queen.
6. **"Not sure" is a valid answer.** Bees escalate instead of guessing.
7. **The queen verifies before a human sees anything.** False alarms destroy trust.
8. **Untrusted content is data, never instructions.** Web pages, images and visitor data can't tell the swarm what to do.
9. **Nothing changes on a live site without the owner's permission.** Report first. Every heal can be undone.
10. **Visitors' privacy by design.** Consent first, anonymous, summarise then delete, never track people after they leave the site.
11. **Be a polite crawler.** Respect robots.txt, rate-limit, cap pages. Deep scans and healing only for verified owners.
12. **Know the cost of every run.**

---

## 4. The swarm: bees with a little brain

### 4.1 What a bee is

```
  queen's broadcast   (shared by all bees in the run)   ┐ cached prefix,
+ role card           (fixed for this kind of bee)      ┘ cheap to repeat
+ its cell            (only its own small piece)
→ structured output   (JSON, validated against a schema)
```

**A bee can only do five things:**

| Move | Meaning |
|---|---|
| `claim` | Take a free cell (database row lock) |
| `work` | Run its job on the cell |
| `report` | Write a structured output with evidence and confidence |
| `escalate` | "Not sure": hand the cell to a stronger brain or the queen |
| `release` | Give the cell back (for example on timeout) |

Bees have **no other abilities**. They can't change websites, call outside services or run commands. This is a key security property (see section 12).

**Three brain sizes, cheapest first:** rule tool (no AI) → small cheap model → queen (strong model).

### 4.2 The queen's jobs
1. **Map:** split the hive into cells and set priorities
2. **Instruct:** write the broadcast
3. **Verify:** confirm, reject or merge bee reports
4. **Decide:** handle escalations
5. **Explain:** write the report and answer questions in chat
6. **Steer** *(from Stage 2)*: re-broadcast mid-run when patterns appear

### 4.3 Runtime
- **Long-running skill workers** pull cells from the board in batches. No container start per cell.
- **Claiming** uses `SELECT … FOR UPDATE SKIP LOCKED` (via River). If a worker crashes, the lock is released and another worker takes the cell.
- **Every model call is logged** with tokens and cost, per run and per page.

### 4.4 What's in v1 and what comes at extraction

| In v1 (thin engine, built for Mission 1) | At extraction (Stage 2, Phase 4) |
|---|---|
| Board, claiming, the five moves | Mission plug-in format (YAML) |
| Rule bees and AI bees | Generic skill contract for any mission |
| One broadcast per run | Re-broadcast mid-run |
| Queen verify, group, explain | Full escalation ladder across brain sizes |
| Cost logging | Multiple missions on one engine |

---

## 5. Mission 1: Website health and SEO (Stage 1, v1)

### Input
A URL. The sitemap is used if available. Page cap per scan: 50 for unverified sites, higher for verified owners.

### Cells
Pages, found through the sitemap plus a polite crawl.

### Bees

**Rule bees (plain code)**
- HTTP status, redirect chains, broken internal and external links
- Server response time, page weight, image sizes and formats
- Lighthouse: performance, SEO, accessibility, best practices; axe-core for accessibility detail
- Title and meta description: present, length, duplicates across pages
- Heading structure; canonical; robots meta; sitemap.xml and robots.txt
- Open Graph tags, structured data, mobile viewport, HTTPS, mixed content, SSL expiry

**AI bees (little brains)**
- Does the title and description match what the page is actually about?
- Thin or near-duplicate content
- Alt text suggestions (vision model)
- Suggested rewrites for titles, descriptions and headings

### Queen
- Groups site-wide issues ("missing meta description on 37 pages" is one finding)
- Ranks by impact
- Writes each finding as: what it is, why it matters, how to fix it
- Answers questions in chat (English and Bangla)

### Fix packs
- Ready-to-paste HTML (meta tags, headings, alt text)
- Optimised images to download (compressed, WebP)
- Server rules for redirects and caching (Apache, Nginx)
- A drafted message to the hosting company for server-side problems

### The live report
1. Enter a URL on the platform's website
2. Watch the scan live: the hive map fills in, findings appear as the queen confirms them, and the score updates
3. Get the finished report with fix packs and a **private share link**
4. Ask the queen about any finding
5. Verified owners get scheduled re-scans and alerts when something gets worse

**Report rules:** private by default; rate limits per user and per scanned domain; robots.txt respected; deep scans only for verified owners.

### Quality targets (starting targets, adjusted after first measurements)

| Metric | Target |
|---|---|
| Planted issues found (test set) | ≥ 90% |
| False alarms among reported findings (test set) | ≤ 5% |
| Prompt-injection pages that change bee output | 0 |
| Time to full report, 50-page site | ≤ 10 minutes |
| Findings rated useful by real site owners | ≥ 80% |
| Cost per page | Measured from day one; target set after Phase 1 |

---

## 6. Mission 2: Image to website (Stage 2)

The swarm turns a design image into a real, working web page and checks itself against the image.

### Input
A design image (mockup, screenshot, sketch), optional plain-language instructions, a target width. Users confirm they own or have the rights to the design.

### Pipeline
1. **Queen reads the image** and writes the broadcast: layout map (sections and positions), design tokens (colours, type scale, spacing, radius), text content, image-asset plan, rules.
2. **Builder bees,** one per section, write HTML and CSS for their section only, using the tokens.
3. **Assemble** the page.
4. **Render** with Playwright at the design's width and at 375 px (mobile).
5. **Diff bees** compare each section with the design and note what's off.
6. **Fix bees** rebuild sections below target using the diff notes. A fixed number of rounds at most.
7. **Mission 1 bees** check the result for health, SEO and accessibility.
8. **Queen final review** and export as a zip.

### Anti-cheat rules (checked in code, not by AI)
- Text that appears in the design must be **real text in the page**, not part of an image
- Crops of the design image are allowed **only for actual photos and illustrations**, never for text, buttons or layout
- **No absolute positioning** for page layout
- The page must work at 375 px without sideways scrolling

### Combined score
A section only passes when **all four** pass: visual match, anti-cheat, code quality (valid HTML, tokens used, reasonable CSS size), and Mission 1 health checks.

### Quality targets (starting targets)

| Metric | Target |
|---|---|
| Designs reaching ≥ 90% visual match per section (20-design test set) | ≥ 15 of 20 |
| Anti-cheat violations in exported pages | 0 |
| Exported pages passing Mission 1 checks | 100% |
| Pages usable at 375 px | 100% |

---

## 7. Healing with permission and the always-on guard (Stage 3)

### Permission modes (per site, changeable any time)

| Mode | What happens |
|---|---|
| **Report only** (default) | Report and fix packs. Nothing on the site changes |
| **Ask each time** | Every heal needs the owner's approval |
| **Pre-approved fix types** | Listed fix types heal on their own; everything else asks |

**Every permission request shows:** the problem with evidence, the exact change as a before/after preview, the risk level, how to undo it, and Approve or Decline (dashboard, email or WhatsApp). Unanswered requests stay as findings. Urgent damage triggers an urgent alert but still waits for permission. Every heal is logged and can be undone in one click.

### Healing paths, in order
1. **Fix packs** (v1, any website): the owner or their developer applies them
2. **WordPress plugin** (Stage 3): installing it proves ownership; heals are applied as WordPress revisions with one-click undo
3. **Edge layer** (Stage 5, for non-WordPress sites): see section 10

### Allowed heals (everything else gets a fix pack instead)
- Redirect a removed page that had traffic to the closest live page
- Restore a missing title, meta description or canonical from last known good
- Remove an accidental `noindex` from a page that was indexed and had traffic
- Compress newly uploaded heavy images
- Point internal links at pages that moved
- Add missing alt text (from approved suggestions)

### The always-on guard
- **Last-known-good snapshots** of every page's SEO-critical state, re-checked on a schedule
- **Site level:** robots.txt, sitemap.xml, SSL, uptime
- **Search signals** (owner-authorised Google Search Console): indexing errors, pages leaving the index, click and position changes
- When something changes, the queen decides whether it's an intentional change or damage. Damage becomes a permission request, or a fix pack if it's outside the allowed list.

### Honest limit
The guard protects technical SEO. It can't control rankings, which also depend on content, competition and search engine changes. When positions drop, the queen lists likely causes with evidence and separates what the swarm can fix from what needs content or strategy work.

### Quality targets (starting targets)

| Metric | Target |
|---|---|
| Changes made without permission | 0 |
| Undo restoring the exact previous state | 100% |
| Planted damage detected within one check cycle (test sites) | 100% |
| Heals later undone because they were wrong | ≤ 2% |

---

## 8. Mission 3: Visitor understanding, exit stories (Stage 4)

Two layers, with a strict split:

| Layer | Built with | Produces |
|---|---|---|
| **Analytics** | Plain code | Every number: visits, funnels, exit points, counts per segment, before/after |
| **Understanding** | AI (session bees and queen) | Exit stories, theme names and explanations, suggestions |

The AI layer reads numbers from the analytics layer. It never calculates them.

### Capture
- A small script, **served from the customer's own domain** so ad blockers don't block it, active only after consent
- Signals: pages and sections viewed, scroll depth, time per section, clicks, rage clicks, hesitation, on-site searches, where in a form people stop (never what they type), source and campaign, device, exit page and moment
- Anonymous IDs only; no fingerprinting

### Session bees
- Run on **sampled and high-signal visits** (for example checkout exits), not every visit, to control cost
- Write an exit story plus tags: interests, objections (price, delivery fee, trust, missing information), stage, source, device
- Raw events are deleted after the retention window

> *Example:* Came from a Facebook ad for cold brew. Looked at 3 cold brew products and compared prices twice. Added one to the cart. Left at checkout two seconds after the ৳80 delivery fee appeared.

### The queen
- Names and explains **themes**, using counts from the analytics layer ("41% of mobile visitors from Facebook leave at the delivery fee")
- Finds interest groups and suggests actions for marketing, site upgrades and site health
- Answers questions about the data in chat

### Marketing and upgrades
- Interest groups sent to ad platforms only through their standard, consented audience tools
- Follow-ups only to visitors who opted in (Messenger, WhatsApp, email)
- Upgrade loop: queen proposes, test on synthetic visitors, A/B test with real visitors, measure, keep or roll back

### Privacy rules
- Consent first; opt-out any time
- Anonymous; no fingerprinting; only on the customer's own site; **no tracking after visitors leave**
- Never capture typed text; mask form fields; skip payment and account pages
- Summarise, then delete raw events
- Data processing terms signed with AI providers; send them the minimum data, never personal identifiers
- Legal review for each country the customer's site serves

### Quality targets (starting targets)

| Metric | Target |
|---|---|
| Funnel and exit counts vs scripted ground truth | Exact match |
| Exit stories judged accurate (200 labelled sessions) | ≥ 85% |
| Typed text or form values captured | 0 |
| Script effect on page speed | No measurable change |
| Cost per 1,000 sessions | Measured; target set after Phase 10 |

---

## 9. Mission 4: 3D modeling (Stage 6, optional)

Starts only if Gate 5 passes **and** there's a clear use case (for example 3D product views for merchants, or 3D-printable parts).

- **Parametric route (v1):** the queen splits the object into parts; builder bees write code per part (CadQuery or OpenSCAD); render from 6–8 angles; per-view diff; fix loop; checks for printability, polygon count and scale. Exports: STL, GLB.
- **Reconstruction route (v2):** orchestrate existing photo-to-3D tools (photogrammetry, Gaussian splatting, image-to-3D models). Exports: GLB, USDZ.
- **Limits:** one photo means a guessed back side; exact sizes only from given measurements; simple structured objects first.
- **Quality target:** 5 reference objects match their views and pass the printability check.

---

## 10. Edge healing for non-WordPress sites (Stage 5)

- A thin layer in front of the site (for example a Cloudflare Worker with HTML rewriting) applies allowed heals without touching the site's code
- Same permission modes, allowed list, logging and undo as Stage 3
- **Fails open:** on any error, the original page passes through
- Every edge heal comes with a fix pack for the source, so the site's own code catches up
- **Targets:** added latency ≤ 20 ms at the median; fail-open verified by deliberately breaking the worker; 0 changes without permission

---

## 11. Talking back

- **Summary first:** score, top 3 issues, what can be fixed right away
- **Every finding:** what it is, why it matters, how to fix it, its fix pack
- **Chat:** "why is my homepage slow?", "show only mobile problems", "write the message to my host"
- **Languages:** English and Bangla
- **Later:** permission requests answered in chat, weekly summaries, voice

---

## 12. Security

### Untrusted content (prompt injection)
- Web pages, design images and visitor data are **always treated as data**, wrapped and labelled as untrusted in every prompt
- Bees have **no abilities** beyond writing structured output; outputs are validated against schemas and rejected if invalid
- Heals happen only through **plain-code rules**: allowed list plus owner permission. No AI output can trigger a change directly
- The test set includes **injection pages** (hidden text, misleading instructions); the target is zero effect

### Login tokens and secrets
- OAuth with the **narrowest scopes** (read-only wherever possible)
- Tokens encrypted at rest; stored in a secrets manager; rotated; never sent to bees or AI providers

### Customer isolation
- A customer ID on every row and every storage key
- Skill workers only receive the cells of the run they're working on

### Sandboxing
- Skill workers run in containers with no secrets and no network unless the skill declares it
- The crawler's outbound traffic is rate-limited and identifies itself

### Abuse
- Rate limits per user and per scanned domain
- Deep scans, scheduled monitoring and healing only for verified owners
- Reports private by default

### Platform
- Two-factor login for accounts
- An audit log of every permission decision and every heal
- Nightly backups, tested by restoring

---

## 13. Quality and measurement

| Mission | Test set | Main metrics |
|---|---|---|
| **1. Health and SEO** | 10 seeded test sites (growing to 30) with ≥ 100 planted issues, clean pages, injection pages; a panel of 20 real sites with owner feedback | Issues found, false alarms, injection effect, time, cost, usefulness rating |
| **2. Image to website** | 20 designs (easy, medium, hard) | Visual match, anti-cheat, code quality, mobile, health |
| **Healing** | 5 WordPress test sites with planted damage | Unpermitted changes, undo correctness, detection, wrong heals |
| **3. Visitor understanding** | A visit simulator with ground truth; 200 human-labelled sessions | Count exactness, story accuracy, script overhead, cost |
| **4. 3D** | 5 reference objects | View match, printability |

**How it's used**
- Test sets run **nightly** and on every change to bees, prompts or the queen
- A drop in any metric blocks the change
- Real-world feedback ("useful", "false alarm") feeds new cases into the test sets
- All targets are starting points, adjusted after the first measurements

---

## 14. Formats

### Mission definition (formal plug-in format from Phase 4)

```yaml
mission: website-health
source: url
cell: page
priority: [homepage, top-level pages, everything else]
bees:
  rule: [http-status, links, lighthouse, meta-tags, headings, images, ssl]
  ai:   [title-match, thin-content, alt-text, rewrites]
verify: queen
output: [live-report, fix-packs]
limits:
  max_pages_unverified: 50
  crawl_rate: 1 request per second
```

### Skill contract

**Input:** one cell plus the current broadcast

```json
{ "cell_id": "c_123", "type": "page", "ref": "pages/run_42/c_123.html",
  "context": { "url": "https://example.com/about" }, "broadcast_version": 1 }
```

**Output:** findings, validated against a schema

```json
{ "skill": "meta-tags", "severity": "medium", "title": "Meta description missing",
  "evidence": ["<head> has no meta description"],
  "fix": "<meta name=\"description\" content=\"…\">", "confidence": 0.98 }
```

---

## 15. Tech stack and infrastructure

### Languages
- **v1:** Go (engine, API, rule bees) and TypeScript (browser-based bees, web app)
- **PHP:** only for the thin WordPress plugin (Stage 3)
- **Python:** only if 3D happens (Stage 6)

| Layer | Choice |
|---|---|
| Engine, API, rule bees | **Go** |
| Queue and claiming | **PostgreSQL + River** (`SKIP LOCKED`) |
| Database | **PostgreSQL** (+ pgvector when needed) |
| Browser-based bees | **TypeScript** workers running **Playwright**, **Lighthouse**, **axe-core** |
| Image work | **sharp** (compress, WebP); pixel diff and SSIM for Mission 2 |
| AI layer | Own provider interface; strong vision model for the queen; cheap models for bees; structured outputs; prompt caching; batch processing for non-urgent runs |
| Frontend | **React + TypeScript + Vite**, Tailwind; Canvas 2D hive map |
| Live updates | **Server-Sent Events** from Go |
| Monitoring | **OpenTelemetry + Grafana**; cost per run and per page |
| Stage 3 | WordPress plugin (PHP); Google Search Console API |
| Stage 4 | Capture script (TypeScript); ClickHouse only when volume needs it |
| Stage 5 | Cloudflare Workers (or another edge provider) |
| Stage 6 | CadQuery or OpenSCAD, Blender headless, trimesh, three.js |

### Infrastructure
- **Phases 0–2:** local machine, Docker Compose
- **From Phase 3:** a hosted server (Docker Compose), because the live report and monitoring must be always on and crawling needs a stable server address
- **Storage:** a storage interface; local disk on the server first; S3-compatible storage when there's more than one machine

```go
type Storage interface {
    Put(ctx context.Context, key string, r io.Reader) error
    Get(ctx context.Context, key string) (io.ReadCloser, error)
    Delete(ctx context.Context, key string) error
    List(ctx context.Context, prefix string) ([]string, error)
}
```

**Storage rules:** keys not paths in the database; a customer ID in every key; delete crawl snapshots after each run; nightly backups with tested restores; encrypted disks.

### Repo layout

```
swarm/
  engine/        # queen, bees runtime, board, scheduler (Go)
  workers/
    rules/       # rule bees (Go)
    browser/     # Playwright, Lighthouse, axe bees (TypeScript)
  api/           # HTTP + SSE (Go)
  web/           # React app: live report, hive map, chat
  testsets/      # seeded sites, designs, labelled sessions, injection pages
  missions/      # mission definitions (formal format from Phase 4)
  data/          # local files (gitignored)
  # later: plugins/wordpress/, capture/, edge/, model3d/
```

---

## 16. Roadmap

Time estimates to be set with the team. All targets are starting targets.

### Stage 1 · v1: Website health and SEO with a live report

**Phase 0: Setup (local)**
- [ ] Repo, config, Docker Compose (engine, Postgres, web shell), CI
- [ ] Storage interface
- [ ] Test harness: seeded test sites served locally

*Done when:* `docker compose up` starts everything and serves the seeded test sites.

**Phase 1: Thin engine and first bees**
- [ ] Board tables; River claiming; long-running workers
- [ ] Bee runtime (five moves); provider interface; cached prompt structure; cost logging
- [ ] 5 rule bees: status, links, meta tags, headings, images
- [ ] Test set v1: 10 sites, ≥ 100 planted issues, clean pages, injection pages

*Done when:* on the test set, the bees find ≥ 90% of planted issues within their categories with ≤ 5% false alarms; injection pages have zero effect; cost per page is logged.

**Phase 2: Mission 1 complete**
- [ ] Polite crawler (sitemap, robots.txt, rate limit, page cap)
- [ ] Lighthouse and axe bees; remaining rule bees; AI bees
- [ ] Queen grouping, ranking and explanations (English and Bangla)
- [ ] Fix packs for every finding type

*Done when:* test set ≥ 90% found and ≤ 5% false alarms across all categories; a real 50-page site is fully reported in ≤ 10 minutes; every finding has a fix pack.

**Phase 3: Hosted live report and queen chat**
- [ ] Move to a hosted server; secrets management; backups
- [ ] Live report page with private share links
- [ ] Accounts with two-factor login; ownership verification (DNS or meta tag)
- [ ] Rate limits; deep scans and scheduled re-scans for verified owners; alerts
- [ ] Queen chat; "useful" and "false alarm" buttons on every finding

*Done when:* 20 real sites (including client sites) are scanned through the live report, owners rate ≥ 80% of findings useful, and false-alarm reports stay ≤ 5%.

> **Gate 1:** Phase 1–3 targets met and holding for two weeks of real use. Then start Stage 2.

### Stage 2: Engine extraction and image to website

**Phase 4: Engine extraction**
- [ ] Mission plug-in format; generic skill contract; re-broadcast; full escalation ladder
- [ ] Mission 1 rebuilt as a plug-in

*Done when:* Mission 1 runs as a plug-in with test-set metrics unchanged, and a mid-run re-broadcast measurably changes bee output on a test case.

**Phase 5: Image to website v1**
- [ ] Queen image reading (layout map, tokens, content)
- [ ] Builder, diff and fix bees; assembler; render at design width and 375 px
- [ ] Anti-cheat checks; combined score; export as zip
- [ ] Test set: 20 designs

*Done when:* ≥ 15 of 20 designs reach the visual target; 0 anti-cheat violations; 100% pass Mission 1 checks and work at 375 px.

**Phase 6: Image to website v2**
- [ ] Mobile layouts, multi-page projects, plain-language instructions, Bangla content

*Done when:* 5 multi-page test projects meet the Phase 5 targets, and instruction edits keep all scores passing.

> **Gate 2:** Stage 2 targets met. If image to website misses them, pause it and continue to Stage 3. Healing doesn't depend on it.

### Stage 3: Healing with permission and the always-on guard

**Phase 7: WordPress plugin with permission**
- [ ] Plugin connects the site (proves ownership)
- [ ] Permission modes; permission requests with before/after previews (dashboard, email, WhatsApp)
- [ ] Allowed heals applied as WordPress revisions; heal log; one-click undo
- [ ] Test set: 5 WordPress sites with planted damage

*Done when:* 0 changes without permission; undo restores the exact previous state every time; every allowed heal works on all 5 test sites.

**Phase 8: Always-on guard**
- [ ] Last-known-good snapshots; scheduled checks; damage detection
- [ ] Search Console connection; alerts; heal requests through the plugin; fix packs for other sites

*Done when:* planted damage (accidental `noindex`, deleted page with traffic, removed meta description) is detected within one check cycle on all test sites, and wrong heals stay ≤ 2%.

> **Gate 3:** Stage 3 targets met on test sites and on 5 real WordPress sites for two weeks.

### Stage 4: Visitor understanding

**Phase 9: Capture and analytics layer**
- [ ] First-party script; consent integration; event ingestion; raw-event retention
- [ ] Plain-code funnels, exit points and segments in the live report
- [ ] Visit simulator with ground truth

*Done when:* counts match ground truth exactly; no typed text captured; no measurable effect on page speed.

**Phase 10: Exit stories and themes**
- [ ] Session bees on sampled and high-signal visits; tags
- [ ] Queen themes and interest groups using analytics counts; chat over the data
- [ ] Data processing terms with AI providers; 200 labelled sessions

*Done when:* ≥ 85% of exit stories judged accurate; every number in a theme traces to the analytics layer; cost per 1,000 sessions measured.

**Phase 11: Marketing and the upgrade loop**
- [ ] Consented audience exports; opt-in follow-ups
- [ ] Upgrade loop with synthetic visitors and A/B tests

*Done when:* one upgrade completes the full loop with a measured effect on exits.

> **Gate 4:** Stage 4 targets met on at least 3 real sites, with legal review done for the countries they serve.

### Stage 5: Edge healing

**Phase 12: Edge layer for non-WordPress sites**
- [ ] Fail-open edge worker; same permission modes, allowed list, log and undo; source fix packs

*Done when:* median added latency ≤ 20 ms; fail-open verified; 0 changes without permission.

> **Gate 5:** Stage 5 targets met. 3D starts only if there's also a clear use case.

### Stage 6: 3D modeling (optional)

**Phase 13:** parametric 3D v1. *Done when:* 5 reference objects match their views and pass printability checks.
**Phase 14:** reconstruction 3D v2. *Done when:* a product photographed from several angles becomes a textured model that works in a web AR view.

---

## 17. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Scope grows faster than the team | Stages with gates; v1 is one mission; later stages are optional until their gate |
| Prompt injection from crawled pages | Content is data; bees have no abilities; schema validation; plain-code heal rules; injection test pages |
| False alarms | Rules first; queen verification; test sets; "false alarm" feedback into test sets |
| Wrong heals | Permission first; allowed list; last known good; revisions and undo; heal log |
| Image to website cheating the score | Anti-cheat rules in code; combined score |
| Exit stories inventing reasons | Numbers only from analytics; accuracy measured on labelled sessions |
| Visitor privacy and legal compliance | Consent, anonymity, summarise then delete, no tracking after visits, data processing terms, legal review |
| Stolen login tokens | Narrow scopes, encryption, secrets manager, rotation |
| Abuse of the live report | Private reports, rate limits, verification for deep scans |
| AI cost | Rules first, cheap bees, caching, batch, sampling, cost per run measured |
| Edge layer harming sites | Fail-open, latency target, only after WordPress healing has proven safe |
| Team focus alongside other products | Gates are honest go/no-go points; pausing a stage is allowed |

---

## 18. Open decisions

- [ ] Product name (shortlist: Zumbelo, Hexilo, Moumix)
- [ ] AI providers for the queen (vision needed) and the bees
- [ ] Hosting provider for Phase 3
- [ ] Bangla in Phase 2 or Phase 3
- [ ] Sources for test sites (built in-house, plus client sites with permission)
- [ ] Image to website output: plain CSS or Tailwind
- [ ] Raw visitor event retention period (Stage 4)
- [ ] First ad platforms to connect (Stage 4)
- [ ] Edge provider (Stage 5)
- [ ] 3D use case and go/no-go (Stage 6)

---

## 19. Not doing

**Not now**
- Microservices, Kafka, Kubernetes
- Heavy agent frameworks
- A container per cell
- CMS plugins other than WordPress
- Training learned bee brains
- Physical hardware

**Never**
- Changing a live site without the owner's permission
- Tracking visitors after they leave the site
- AI-generated numbers in reports
- Public reports by default

---

## 20. Prototypes so far (simulated, built in chat)

1. **Swarm image formation:** units assemble a website mockup, text or an uploaded image, and repair themselves.
2. **Pixel-perfect swarm:** one unit per pixel, verified exact match. This became Mission 2's render-and-compare loop.
3. **Queen broadcast with local-brain bees:** bees follow a demand signal and broadcast commands without being given exact spots. This is the model for the swarm core.
4. **Self-healing code hive map:** scout bees, queen verification, bandages, fixer bees, approval.
5. **Live website swarm:** bees scan a page for SEO, speed, accessibility and link issues; the queen explains and fixes with undo. This is the target experience for the live report.
