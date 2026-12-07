# Swarm Platform: Project Plan

Draft v0.3 · 7 December 2026

**Changes in v0.3:** added **Mission 3: 3D modeling**, to be built right after the web missions (Phases 6 and 7).

**Changes in v0.2:** the first build targets **general websites** (any URL), not a specific CMS. CMS plugins move to later. The first build has three parts:

1. **The swarm itself:** bees with a "little brain" that follow the queen's instructions
2. **Mission 1: Website health and SEO** for any URL
3. **Mission 2: Image to website,** where the swarm builds a real web page from an image

---

## 1. Summary

One smart **queen** model coordinates many cheap **bees**. The queen understands the goal, writes the instructions every bee follows, checks the bees' work and steers the swarm while it runs. Each bee has a **little brain**: it knows one job, sees only its own small piece of the work, follows the queen's current instructions, and reports back in a fixed format.

The same engine runs different **missions**, shows the work live on a **hive map**, and the queen **talks back** in plain language: what it found and how to fix it.

**Order:** general websites first → 3D modeling → CMS plugins (WordPress and others) → more missions → physical swarms later.

---

## 2. Core concepts

| Term | Meaning |
|---|---|
| **Hive** | What the swarm works on: a website, an image being turned into a website, or an object being modeled in 3D |
| **Cell** | One small unit of work: a page, a section of a page, an image, one part of a 3D object |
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

## 7. Mission 3: 3D modeling (after the web missions)

The swarm builds a 3D model of an object. It reuses the swarm core and Mission 2's render-and-compare loop, but compares from **several angles** instead of one flat image.

### Input
- Photos from several angles (best), one image, a text description, or a sketch with measurements
- Purpose: **visual** (web, AR, games) or **exact** (3D printing, manufacturing)

### Two routes, chosen by the queen

| Route | Best for | How |
|---|---|---|
| **Parametric** (model as code) | Structured objects with real dimensions: furniture, boxes, enclosures, mugs, spare parts | Bees write code (CadQuery, OpenSCAD or Blender scripts) for one part each. Exact and editable: change "leg height 45 cm" and it rebuilds |
| **Reconstruction** | Realistic models of real objects from photos | The swarm orchestrates existing tools: photo scanning (photogrammetry), 3D Gaussian Splatting, image-to-3D AI models |

### Pipeline (parametric route, v1)

1. **Queen reads the input** and writes the broadcast: the object, its parts (for a chair: seat, legs, back, joints), dimensions and proportions, units, materials and colours, level of detail, purpose.
2. **Builder bees:** one per part. Each writes code for its part only.
3. **Assembler:** joins the parts and applies constraints (alignment, contact, symmetry).
4. **Render bees:** render the model from 6–8 fixed angles, matching the input photo angles where known.
5. **Diff bees:** compare each view with the input (outline and appearance), give a match score per view, and write notes like "back too tall" or "legs too thin".
6. **Fix bees:** adjust the parameters of the parts that are off. Repeats up to a fixed number of rounds.
7. **Check bees:**
   - 3D printing: closed (watertight) shape, wall thickness, overhangs
   - Web and AR: polygon count, file size
   - Everything: consistent scale and units
8. **Queen final review** and export.

### Output
- **STL** (3D printing), **GLB/glTF** (web and AR), **USDZ** (Apple AR), **STEP** (engineering CAD, parametric route)
- A browser 3D viewer (three.js) where the parts form the hive map, with a match score per view
- Editable parameters ("leg height: 45 cm") that rebuild the model

### Limits for v1
- From one photo, the back of the object is a guess. Ask for several angles and mark guessed areas clearly.
- Exact measurements only when they are given as input.
- Start with simple structured objects. Organic shapes (faces, animals, clothing) come later through the reconstruction route.

### Use cases
3D and AR product views for online shops, 3D-printed spare parts, game and AR assets, quick room or building models.

---

## 8. Talking back

- **Summary first:** score, top 3 issues, what can be fixed right away
- **Every finding:** what it is, why it matters, how to fix it, plus its fix pack
- **Chat:** "why is my homepage slow?", "show only mobile problems", "write the message to my host", "make the hero section match better"
- **Languages:** English and Bangla
- **Later:** voice, weekly email summary

---

## 9. Mission definition format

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

## 10. Skill contract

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

## 11. Tech stack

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
| 3D modeling (Mission 3) | **CadQuery or OpenSCAD** (model as code), **Blender** headless (rendering, conversion), **trimesh** (mesh checks), **three.js** (browser viewer); later photogrammetry (e.g. COLMAP), 3D Gaussian Splatting and image-to-3D models |
| Hosting | **Docker Compose** on one machine; a separate GPU worker later for heavy 3D jobs |
| Monitoring | **OpenTelemetry + Grafana**, token cost per run |

---

## 12. Storage (local first)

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

## 13. Repo layout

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
    model3d/     # part-builder, assembler, render-views, mesh-checks
  missions/
    website-health.yaml
    image-to-website.yaml
    object-to-3d.yaml
  api/           # HTTP + SSE
  web/           # React app: hive map, report, chat
  data/          # local files (gitignored)
```

---

## 14. Roadmap

Time estimates to be set with the team.

**Status (7 December 2026):** v0.3 replaces v0.2 ([Swarm Platform Plan v0.2.md](Swarm%20Platform%20Plan%20v0.2.md)), whose Met notes have the detail. Already built under v0.2 and kept: the engine core, website health, the live hive map, **healing and policy** (bandages, fixes with re-check proof, approvals, HTML report) and **code security** (local repositories: Semgrep, gitleaks, OSV-Scanner, an access-control AI bee, fix branches proven by tests). Catalog cleanup was skipped. The Phase 1 and 3 gaps (versioned broadcast with re-broadcast and queen steering, escalation, role cards, queen chat in English and Bangla) are closed; see the Met notes. Next: Phase 4.

### Phase 0: Setup
- [x] Repo, config, `.env`, Docker Compose (engine, Postgres, web shell)
- [x] Storage interface with `LocalStorage`
- [x] Basic CI

**Done when:** `docker compose up` starts everything.

### Phase 1: The swarm core
- [x] Board tables; River-based claiming
- [x] Bee runtime: role cards, the five moves, rule-tool and model bees *(role cards are `runner: model` skills; "unsure" hands a cell or a report up)*
- [x] Queen loop: map, broadcast (versioned), verify and merge, re-broadcast, escalations *(re-broadcast by a person, a chat proposal, or the queen at 30% and 60% of the scan)*
- [x] Provider interface (vision-capable queen), structured outputs, cost logging

**Done when:** a test mission with two bee types runs end to end, and a mid-run re-broadcast visibly changes what bees report.

**Met (7 December 2026):** run 17 of `writing-check` (40 texts; the `double-words` rule bee and the `text-clarity` role-card bee, 2 bees). The queen wrote v1 from the mission's seed plus 6 rules of her own. At about 20% a question in Bangla got a grounded Bangla answer and a proposal (reports in Bangla); "Send to the swarm" made it v2, and every report made under v1 is in English and every one under v2 in Bangla. At 60% the queen steered by herself (v3: text-clarity's duplicate repeated-word reports are ignored, since the rule bee covers them). An unsure text-clarity bee handed one cell up and the queen redid it (3 reports, marked as escalated). 81 confirmed, 9 merged, 13 rejected; $0.51 against a $0.50 budget (the last verifications fell back to rules). Tests cover filters, the escalation ladder (rule, bee model, queen), a mid-run chat proposal, and the API. Limits: the queen's steering may not silence high or critical reports; her rules are clipped to the broadcast's limits; chat has no login yet, like approvals.

### Phase 2: Mission 1, website health and SEO
- [x] Polite crawler (sitemap, robots.txt, rate limit, page cap) *(robots.txt, rate limit, page cap, JavaScript rendering; sitemap not read yet)*
- [ ] Rule bees and AI bees *(rule bees: links, Lighthouse, axe, SEO tags; AI bees for title match, thin content, alt text not yet)*
- [x] Queen grouping, ranking and report; fix packs *(meta descriptions ready to paste; other fix packs later)*

**Done when:** a scan of a real 50-page site gives grouped, ranked findings with no obvious false alarms.

### Phase 3: Hive map and queen chat
- [x] Live hive map (pages as cells), log, score
- [x] Findings with fix packs
- [x] Queen chat (English and Bangla) *(per run, about any cell; may propose a broadcast change)*

**Done when:** you can watch a scan live and ask the queen about any finding.

**Met (7 December 2026):** the run view has a queen panel (current broadcast, version history) and a chat. Selecting a cell lets you ask about it; she answers in the language you wrote in, from the run's counts, reports, broadcast, log and the cell, and her proposals carry a "Send to the swarm" button. Cells show which broadcast version each report was made under and how escalations were decided.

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

### Phase 6: Mission 3, 3D modeling v1 (parametric)
- [ ] Queen object analysis: parts, dimensions, broadcast
- [ ] Part builder bees (CadQuery or OpenSCAD) and assembler
- [ ] Headless multi-angle rendering (Blender) and per-view diff
- [ ] Check bees: watertight shape, wall thickness, polygon count, scale
- [ ] three.js viewer with parameter editing; export STL and GLB

**Done when:** five test objects (for example a mug, a table, a chair, a box with lid and a phone stand) each produce a model that matches its reference views and passes the printability check.

### Phase 7: 3D modeling v2 (reconstruction)
- [ ] Multi-photo reconstruction (photogrammetry or Gaussian splatting) as bee skills
- [ ] Image-to-3D AI model integration as a bee skill
- [ ] Mesh cleanup and texture bees
- [ ] AR export (USDZ) and web embed

**Done when:** a product photographed from several angles becomes a textured model that works in a web AR view.

### Later
- CMS plugins (WordPress first): fixes applied directly, with revisions and undo
- Other missions: catalog cleanup, code security, data quality, synthetic visitors, customer voice
- Accounts, billing, ownership verification at scale
- Learned bee brains; WebGPU swarm visuals
- Physical swarms

---

## 15. Risks and mitigations

| Risk | Mitigation |
|---|---|
| False alarms | Rule tools first, queen verification, re-broadcasts, "mark as false alarm" feedback |
| Bees going off-track | Tight role cards, local view only, structured outputs, escalation instead of guessing |
| AI cost | Rules first, cheap bees, prompt caching, batch, per-run cost limits |
| Crawling harms or annoys sites | robots.txt, rate limits, page caps, clear user agent |
| Image to website quality on complex designs | Section-by-section loop, round limits, honest match scores, start with simple landing pages |
| Fonts and images inside the design | Closest available fonts; crop, placeholder or generate images; flag in the report |
| Copying other people's sites | Users confirm they own or have rights to the design; refuse clones of other brands' login or payment pages |
| 3D from too little input | Ask for more angles; mark guessed areas; match score per view |
| 3D jobs are heavy to compute | Separate GPU worker; queue limits per plan |
| Copying protected 3D designs | Users confirm they own or have rights to the object's design |
| Local storage is a single point of failure | Nightly backups; move to cloud storage when multi-machine |

---

## 16. Open decisions

- [ ] Product name (shortlist: Zumbelo, Hexilo, Moumix)
- [ ] AI provider(s) for the queen (vision needed) and the bees
- [ ] HTML output style for image to website: plain CSS or Tailwind
- [ ] Page cap and pricing per scan
- [ ] Bangla in the first release or the second
- [ ] 3D: CadQuery (Python) or OpenSCAD for model-as-code
- [ ] 3D: which reconstruction tools to integrate in v2

---

## 17. Not doing now

- CMS plugins (moved to later)
- Microservices, Kafka, Kubernetes
- Heavy agent frameworks
- Training learned brains
- Physical hardware

---

## 18. Prototypes so far (simulated, built in chat)

1. **Swarm image formation:** units assemble a website mockup, text or an uploaded image and repair themselves.
2. **Pixel-perfect swarm:** one unit per pixel, verified exact match. The same idea becomes the render-and-diff loop in Mission 2.
3. **Queen broadcast with local-brain bees:** bees follow a demand signal and broadcast commands without being given exact spots. This is the model for the swarm core.
4. **Self-healing code hive map:** scout bees, queen verification, bandages, fixer bees, approval.
5. **Live website swarm:** bees scan a page for SEO, speed, accessibility and link issues; the queen explains and fixes with undo.
