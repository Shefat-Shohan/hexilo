# Swarm Platform: Project Plan

Draft v0.2 · 7 December 2026

**Changes from v0.1:** the first build targets **general websites** (any URL), not a specific CMS. CMS plugins move to later. The first build has three parts:

1. **The swarm itself:** bees with a "little brain" that follow the queen's instructions
2. **Mission 1: Website health and SEO** for any URL
3. **Mission 2: Image to website,** where the swarm builds a real web page from an image

---

## 1. Summary

One smart **queen** model coordinates many cheap **bees**. The queen understands the goal, writes the instructions every bee follows, checks the bees' work and steers the swarm while it runs. Each bee has a **little brain**: it knows one job, sees only its own small piece of the work, follows the queen's current instructions, and reports back in a fixed format.

The same engine runs different **missions**, shows the work live on a **hive map**, and the queen **talks back** in plain language: what it found and how to fix it.

**Order:** general websites first → CMS plugins (WordPress and others) → more missions → physical swarms later.

---

## 2. Core concepts

| Term | Meaning |
|---|---|
| **Hive** | What the swarm works on: a website, or an image being turned into a website |
| **Cell** | One small unit of work: a page, a section of a page, an image |
| **Bee** | A cheap worker with a little brain that does one job on one cell |
| **Role card** | A bee's fixed job description: what it does, what it outputs, examples |
| **Broadcast** | The queen's current instructions to every bee in the run: goal, rules, priorities, style |
| **Board** | The shared space (database tables) where cells, claims, findings and messages live |
| **Queen** | A strong AI model. Maps the hive, writes the broadcast, verifies findings, merges duplicates, steers the run, reports and chats |
| **Mission** | A plug-in that defines source, cells, bee roles, checks, fixes and policy |
| **Demand** | Priority signal. More important cells attract bees first |
| **Escalation** | A bee that is unsure hands the cell up instead of guessing |
| **Fix pack** | For general websites: ready-to-use fixes (code snippets, optimised files, server rules) |

---

## 3. Principles

1. **Engine general, missions specific.** A new use case is a new mission, never an engine change.
2. **Little brains, clear instructions.** Bees know one job, see one cell, and follow the broadcast. All intelligence about the big picture lives in the queen.
3. **Rules before AI.** Deterministic tools do most checks. AI bees handle judgement. The queen handles the whole picture.
4. **"I'm not sure" is a valid answer.** Bees escalate rather than guess.
5. **The queen verifies before a human sees anything.** False alarms destroy trust.
6. **Every fix or build comes with proof:** a re-check, a passing test, or a measured visual match.
7. **Know the cost of every run.**
8. **Be a polite crawler.** Respect robots.txt, rate-limit, cap pages. Fixes and deep scans only for sites the user owns.

---

## 4. The swarm: bees with a little brain

This is the core of everything and gets built first.

### 4.1 What a bee is

A bee's brain is assembled from three parts, and it produces one structured output:

```
  queen's broadcast   (shared by all bees in this run)
+ role card           (fixed for this kind of bee)
+ its cell            (only its own small piece of work)
→ structured output   (findings, or code, as JSON)
```

- **Role card:** one job, allowed outputs, 2–3 examples. Short.
- **Local view:** only its cell (one page's extract, one section of an image). Never the whole site.
- **Broadcast:** what matters right now, from the queen.
- **No long memory.** Anything shared goes through the board.

**A bee can only do five things:**

| Move | Meaning |
|---|---|
| `claim` | Take a free cell (database row lock) |
| `work` | Run its job on the cell |
| `report` | Write output to the board, with evidence and confidence |
| `escalate` | "Not sure": hand the cell to a stronger brain or the queen |
| `release` | Give the cell back (e.g. timeout) |

**Three brain sizes, cheapest first:**

1. **Rule tool** (no AI): Lighthouse, link checker, HTML parser, image diff
2. **Small, cheap model:** judgement on one cell
3. **Queen (strong model):** only for escalations and the big picture

Later: small models fine-tuned per role, and learned brains trained in simulation.

### 4.2 The queen's broadcast

The queen writes the broadcast at the start of a run and can **re-broadcast mid-run** to steer the swarm. For example: "too many false alarms on alt text, only report images wider than 20 px".

```yaml
broadcast:
  version: 2
  mission: website-health
  goal: "Find what hurts speed, SEO and usability on example.com"
  rules:
    - "Report only what you can prove with evidence from your cell"
    - "If confidence is below 0.6, escalate instead of reporting"
    - "Only report images wider than 20 px"        # added in version 2
  priorities: [broken pages, speed, seo, accessibility]
  language: en                                     # or bn for Bangla reports
```

Bees always read the latest broadcast version when they claim a new cell.

### 4.3 The queen's jobs

1. **Map:** split the hive into cells and set demand
2. **Instruct:** write the broadcast
3. **Verify:** confirm, reject or merge bee reports
4. **Steer:** re-broadcast when patterns appear
5. **Decide:** handle escalations
6. **Report and talk back:** summary, fixes, and a chat that answers questions

### 4.4 The board (database tables)

`hives` · `cells` · `claims` · `broadcasts` (versioned) · `reports` · `escalations` · `findings` (after verification) · `artifacts` (files) · `runs` (with cost)

### 4.5 Cost

The broadcast and role cards are the same across thousands of bee calls, so **prompt caching** makes repeated calls cheap. Non-urgent runs can use **batch processing**. Every model call is logged with its token cost per run.

---

## 5. Mission 1: Website health and SEO (any URL)

### Input
A URL (and its sitemap if available). Page cap per run.

### Cells
Pages, found through the sitemap plus a polite crawl.

### Bees

**Rule bees (no AI)**
- HTTP status, redirect chains, broken internal and external links
- Server response time, page weight, image sizes and formats
- Lighthouse: performance, SEO, accessibility, best practices
- Title and meta description: present, length, duplicates across pages
- Heading structure (one H1, logical order)
- Canonical, robots meta, sitemap.xml and robots.txt present
- Open Graph and social tags, structured data present
- Mobile viewport, HTTPS, mixed content, SSL certificate expiry

**AI bees (little brains)**
- Does the title and description match what the page is actually about?
- Thin or near-duplicate content
- Alt text suggestions (vision model looks at the image)
- Suggested rewrites for titles, descriptions and headings

### Queen
- Groups site-wide issues ("missing meta description on 37 pages" is one finding, not 37)
- Ranks by impact
- Writes the plain-language report: what, why it matters, how to fix
- Answers questions in chat (English or Bangla)

### Fix packs (general websites, no CMS)
- Ready-to-paste HTML (meta tags, heading fixes, alt text)
- Optimised image files to download (compressed, WebP)
- Server rules for redirects and caching (Apache, Nginx)
- A drafted message to the hosting company when the issue is server-side

### Output
Hive map of pages, health score, grouped findings, fix packs, chat.

---

## 6. Mission 2: Image to website

The swarm turns an image (a design mockup or screenshot) into a real, working web page. It also checks itself against the image until it matches.

### Input
- An image (design mockup, screenshot, sketch)
- Optional instructions ("for a coffee shop", "Bangla and English", "make the button say Order now")
- Target width (desktop first, mobile check after)

### Pipeline

1. **Queen reads the image** and writes the broadcast:
   - **Layout map:** sections (nav, hero, features, cards, footer) with their position on the image
   - **Design tokens:** colours sampled from the image, type scale, spacing scale, corner radius
   - **Content:** text read from the image; placeholders where unreadable
   - **Image assets plan:** crop from the source, placeholder, or generated
   - **Rules:** semantic HTML, mobile-first CSS, accessible, use tokens only, no external scripts
2. **Builder bees:** one per section. Each sees only its section of the image plus the broadcast, and writes HTML and CSS for that section only.
3. **Assemble:** the engine stitches the sections into one page.
4. **Render:** a headless browser (Playwright) renders the page at the image's width and takes a screenshot.
5. **Diff bees:** compare each section of the screenshot with the same section of the original image, give a visual match score, and mark where it's off.
6. **Fix bees:** sections below the target are rebuilt using the diff feedback ("button 12 px too low, colour too light"). This repeats for a fixed maximum number of rounds.
7. **Health and SEO bees** run Mission 1's checks on the result, so the generated page passes its own health check.
8. **Queen final review:** consistency across sections, mobile layout check, export.

### Output
- Static HTML and CSS (download as a zip)
- Report: visual match per section, health score
- Live view: the hive map shows sections assembling and their match scores rising

### Visual match target
Start with ~90% match per section and tune it on real test images. Pixel-perfect is the aim; "very close and fully responsive" is the realistic standard for v1.

---

## 7. Talking back

- **Summary first:** score, top 3 issues, what can be fixed right away
- **Every finding:** what it is, why it matters, how to fix it, plus its fix pack
- **Chat:** "why is my homepage slow?", "show only mobile problems", "write the message to my host", "make the hero section match better"
- **Languages:** English and Bangla
- **Later:** voice, weekly email summary

---

## 8. Mission definition format

```yaml
mission: website-health
source: url
cell: page
priority: [homepage, top-level pages, everything else]
bees:
  rule:  [http-status, links, lighthouse, meta-tags, headings, images, ssl]
  ai:    [title-match, thin-content, alt-text, rewrites]
verify: queen
output: [report, fix-pack, hive-map]
limits:
  max_pages: 200
  crawl_rate: 1 request per second
```

---

## 9. Skill contract

**Input:** one cell plus the current broadcast

```json
{ "cell_id": "c_123", "type": "page", "ref": "pages/run_42/c_123.html",
  "context": { "url": "https://example.com/about" }, "broadcast_version": 2 }
```

**Output:** findings (or an artifact for builder bees)

```json
{ "skill": "meta-tags", "severity": "medium", "title": "Meta description missing",
  "evidence": ["<head> has no meta description"], "fix": "<meta name=\"description\" content=\"…\">",
  "confidence": 0.98 }
```

**Packaging:** each skill is a container. Input is read-only, with one writable output folder, a hard timeout, and no network unless the skill declares it.

---

## 10. Tech stack

| Layer | Choice |
|---|---|
| Engine (queen loop, scheduler, bee runtime) | **Go** |
| Work queue and cell claiming | **PostgreSQL + River** (`SELECT … FOR UPDATE SKIP LOCKED`) |
| Database | **PostgreSQL + pgvector** |
| File storage | **Local disk now** behind a storage interface; S3-compatible later |
| AI layer | **Own provider interface**; strong **vision-capable** model for the queen; cheap models for bees; structured JSON outputs; prompt caching; batch |
| Crawling and rendering | **Playwright** (headless Chromium) in a Node skill container |
| Website checks | **Lighthouse**, **axe-core**, own link checker and HTML parser |
| Image diff | **SSIM / pixel diff** (e.g. pixelmatch) in a skill container |
| Image optimisation | **sharp** or **libvips** (compress, WebP) |
| Bee skills | **Containers** with one input/output contract |
| Frontend | **React + TypeScript + Vite, Tailwind** |
| Hive map | **Canvas 2D** first, PixiJS / WebGPU later |
| Live updates | **Server-Sent Events** from Go |
| Hosting | **Docker Compose** on one machine |
| Monitoring | **OpenTelemetry + Grafana**, token cost per run |

---

## 11. Storage (local first)

```go
type Storage interface {
    Put(ctx context.Context, key string, r io.Reader) error
    Get(ctx context.Context, key string) (io.ReadCloser, error)
    Delete(ctx context.Context, key string) error
    List(ctx context.Context, prefix string) ([]string, error)
}
```

```
data/
  pages/<run-id>/       # crawled pages and screenshots
  builds/<run-id>/      # image-to-website: sections, renders, diffs, final site
  reports/<run-id>/     # findings, fix packs, exports
```

- Store **keys, not paths**, in the database
- Keep `data/` out of the code repo
- Delete crawl snapshots after the run; keep reports and builds
- Nightly backup of `data/` and a Postgres dump
- Encrypt the disk

---

## 12. Repo layout

```
swarm/
  engine/
    queen/       # map, broadcast, verify, steer, report
    bees/        # bee runtime: claim, work, report, escalate, release
    board/       # database access
    scheduler/
  skills/
    health/      # http-status, links, lighthouse, ssl, images
    seo/         # meta-tags, headings, title-match, rewrites
    build/       # section-builder, assembler
    render/      # playwright render + screenshot
    diff/        # visual match per section
  missions/
    website-health.yaml
    image-to-website.yaml
  api/           # HTTP + SSE
  web/           # React app: hive map, report, chat
  data/          # local files (gitignored)
```

---

## 13. Roadmap

Time estimates to be set with the team.

### Phase 0: Setup
- [ ] Repo, config, `.env`, Docker Compose (engine, Postgres, web shell)
- [ ] Storage interface with `LocalStorage`
- [ ] Basic CI

**Done when:** `docker compose up` starts everything.

### Phase 1: The swarm core
- [ ] Board tables; River-based claiming
- [ ] Bee runtime: role cards, the five moves, rule-tool and model bees
- [ ] Queen loop: map, broadcast (versioned), verify and merge, re-broadcast, escalations
- [ ] Provider interface (vision-capable queen), structured outputs, cost logging

**Done when:** a test mission with two bee types runs end to end, and a mid-run re-broadcast visibly changes what bees report.

### Phase 2: Mission 1, website health and SEO
- [ ] Polite crawler (sitemap, robots.txt, rate limit, page cap)
- [ ] Rule bees and AI bees
- [ ] Queen grouping, ranking and report; fix packs

**Done when:** a scan of a real 50-page site gives grouped, ranked findings with no obvious false alarms.

### Phase 3: Hive map and queen chat
- [ ] Live hive map (pages as cells), log, score
- [ ] Findings with fix packs
- [ ] Queen chat (English and Bangla)

**Done when:** you can watch a scan live and ask the queen about any finding.

### Phase 4: Mission 2, image to website v1
- [ ] Queen image reading: layout map, tokens, content
- [ ] Builder bees per section; assembler
- [ ] Render, diff and fix loop
- [ ] Health and SEO check on the result; export as zip

**Done when:** three test images (simple landing pages) each produce a page that reaches the match target and passes its own health check.

### Phase 5: Image to website v2 and polish
- [ ] Mobile layout from a desktop image
- [ ] Multi-page sites from several images
- [ ] Instructions in plain language ("make it Bangla", "add a contact form")
- [ ] Better report exports

### Later
- CMS plugins (WordPress first): fixes applied directly, with revisions and undo
- Other missions: catalog cleanup, code security, data quality, synthetic visitors, customer voice
- Accounts, billing, ownership verification at scale
- Learned bee brains; WebGPU swarm visuals
- Physical swarms

---

## 14. Risks and mitigations

| Risk | Mitigation |
|---|---|
| False alarms | Rule tools first, queen verification, re-broadcasts, "mark as false alarm" feedback |
| Bees going off-track | Tight role cards, local view only, structured outputs, escalation instead of guessing |
| AI cost | Rules first, cheap bees, prompt caching, batch, per-run cost limits |
| Crawling harms or annoys sites | robots.txt, rate limits, page caps, clear user agent |
| Image to website quality on complex designs | Section-by-section loop, round limits, honest match scores, start with simple landing pages |
| Fonts and images inside the design | Closest available fonts; crop, placeholder or generate images; flag in the report |
| Copying other people's sites | Users confirm they own or have rights to the design; refuse clones of other brands' login or payment pages |
| Local storage is a single point of failure | Nightly backups; move to cloud storage when multi-machine |

---

## 15. Open decisions

- [ ] Product name (shortlist: Zumbelo, Hexilo, Moumix)
- [ ] AI provider(s) for the queen (vision needed) and the bees
- [ ] HTML output style for image to website: plain CSS or Tailwind
- [ ] Page cap and pricing per scan
- [ ] Bangla in the first release or the second

---

## 16. Not doing now

- CMS plugins (moved to later)
- Microservices, Kafka, Kubernetes
- Heavy agent frameworks
- Training learned brains
- Physical hardware

---

## 17. Prototypes so far (simulated, built in chat)

1. **Swarm image formation:** units assemble a website mockup, text or an uploaded image and repair themselves.
2. **Pixel-perfect swarm:** one unit per pixel, verified exact match. The same idea becomes the render-and-diff loop in Mission 2.
3. **Queen broadcast with local-brain bees:** bees follow a demand signal and broadcast commands without being given exact spots. This is the model for the swarm core.
4. **Self-healing code hive map:** scout bees, queen verification, bandages, fixer bees, approval.
5. **Live website swarm:** bees scan a page for SEO, speed, accessibility and link issues; the queen explains and fixes with undo.
