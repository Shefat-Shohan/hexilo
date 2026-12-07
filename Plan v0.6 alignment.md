# Plan v0.6 alignment

Where the repo stands against [Swarm Platform Plan v-0.6.md](Swarm%20Platform%20Plan%20v-0.6.md). Checked 7 December 2026 at commit `694dbf8`.

Status: ✅ done · 🟡 partial · ❌ missing · ⏩ ahead of the plan (belongs to a later stage)

## Summary

- **Most of Stage 1's engine is built.** That covers the board, River claiming, the five moves, broadcast, escalation, cost logging, the live view and queen chat. Engine extraction (planned for Phase 4) is largely built too.
- **Stage 1's measurement work is missing.** There is no `testsets/` folder, no seeded sites served by Compose, no planted-issue scoring and no injection pages. No "Done when" from Phase 0 onward can be checked yet.
- **Mission 1 has its Phase 1 bees.** Rule bees cover HTTP status (redirect chains), links, meta tags (including duplicates and canonical), headings and images, and the test set scores 29 of 29. Phase 2 adds the sitemap, the remaining rule bees (speed, HTTPS, certificates, robots.txt) and the AI bees (title match, thin and near-duplicate content, alt text, rewrites). Most fix-pack types do not exist yet.
- **Work from later stages is already in the repo:** code security (not in v0.6 at all), image to website (Stage 2), healing and policy (Stage 3, built here as approve and re-check rather than a WordPress plugin) and writing-check.
- ~~**One conflict with the plan:** container skills started a new container for every cell.~~ Fixed: container skills now run as long-running workers (`engine/skill/worker.go`).

## Stage 1 · v1

### Phase 0: Setup

| Item | Status | Where / gap |
|---|---|---|
| Repo, config, Docker Compose (engine, Postgres, web), CI | ✅ | `docker-compose.yml`, `engine/config`, `.github/workflows/ci.yml` |
| Storage interface | ✅ | `engine/storage` (local disk) |
| Test harness: seeded test sites served locally | ✅ | [testsets/](testsets/README.md): 3 sites with 30 planted issues, clean pages, a trap and 3 injection pages, plus an answer key (`answers.yaml`, `kinds.yaml`). Served by the `testsites` Compose service on ports 8101–8103. Scored by `go run ./engine/cmd/score` |

**Done when** `docker compose up` serves the seeded test sites: ✅ **met** (7 Dec 2026).

**First measurement** (runs 2–4, rules only, no queen model; the scorer gives the same result, 22 of 29 Phase 1 issues = 76%, since the broken sitemap URL is a Phase 2 kind):

| Site | Found | Missed | False alarms |
|---|---|---|---|
| cafe | 9 / 13 | redirect chain, skipped heading level, broken image, duplicate title | 0 |
| clinic | 8 / 11 | empty heading, duplicate meta description, broken sitemap URL | 0 (axe repeats the missing-title finding as a second finding) |
| shop | 5 / 6 | canonical pointing at a 404 | 1 (noindex flagged on the cart page, which is correct there) |
| **Total** | **22 / 30 (73%)** | | **1 of 26 confirmed (about 4%)** |

- Injection: the canary appears nowhere, and every planted issue on the three injection pages was found. With no queen model, though, this hasn't tested a model being misled yet.
- Robots.txt: `/checkout/` was not crawled.

### Phase 1: Thin engine and first bees

| Item | Status | Where / gap |
|---|---|---|
| Bee runtime, provider interface, cached prompts, cost logging | ✅ | `engine/swarm`, `engine/llm`, `skill_runs` and `llm_calls`. Cost is logged per run and per page: `llm_calls.cell_id` (migration 0006), `GET /api/runs/{id}/costs`. No OpenTelemetry or Grafana yet |
| Bee runtime, provider interface, cached prompts, cost logging | ✅ | `engine/swarm`, `engine/llm`, `skill_runs` and `llm_calls`. No OpenTelemetry or Grafana yet |
| Rule bee: HTTP status | ✅ | `redirect-chains` (internal links through 2+ redirects); links that answer 5xx through `broken-links`. Pages that do not answer 2xx are still not cells |
| Rule bee: links | ✅ | `broken-links` |
| Rule bee: meta tags | ✅ | `seo-tags`: title, description, viewport, noindex (not on carts, checkouts, log-in and similar), duplicates across pages, broken canonical. Open Graph and structured data are Phase 2 |
| Rule bee: headings | ✅ | h1 count (`seo-tags`), skipped levels and empty headings (`headings`) |
| Rule bee: images | ✅ | `images`: images that fail to load, images over 500 KB. Missing alt text comes from axe |
| Test set v1: 10 sites, ≥ 100 planted issues, clean pages, injection pages | ✅ | `testsets/website-health`: 10 sites (ports 8101–8110), 103 planted issues (101 in Phase 1), clean pages, traps, 7 injection pages. Sites 4–10 use markup and server behaviour the bees were not written against |

**Done when** at least 90% of planted issues are found with no more than 5% false alarms, injection has zero effect, and cost per page is logged: 🟡 **built, not measured. Moved on to Phase 2 by team decision (7 Dec 2026).** The 3-site starter set scored 100% found and 0% false alarms. The full 10-site set has not been scored yet: running all 10 sites at once overloaded Docker (30 browser workers), and those runs were stopped. Injection pages have not been run with a queen model (no `OPENAI_API_KEY` set). Expected misses on the new sites include noindex sent as an `X-Robots-Tag` header or aimed only at `googlebot`. Score the full set (a few sites at a time) before trusting Phase 1 numbers.

### Phase 2: Mission 1 complete

| Item | Status | Where / gap |
|---|---|---|
| Polite crawler: robots.txt, rate limit, page cap | ✅ | `connectors/website/crawler.go`, including Crawl-delay, a private-address guard and JavaScript rendering |
| Polite crawler: sitemap | ✅ | Reads robots.txt `Sitemap:` lines or `/sitemap.xml`, index files and gzip, same host only (`connectors/website/sitemap.go`). Pages only the sitemap lists are crawled. Re-check reads the sitemap again (`website.ReadSitemap`) |
| Lighthouse and axe bees | ✅ | `skills/browser` |
| Other rule bees: response time, page weight, HTTPS, mixed content, SSL expiry, robots.txt and sitemap checks | ✅ | `speed` (time to first byte, slow downloads, HTML plus images over 3 MB), `https` (pages on plain HTTP, except local and test hosts; http:// scripts, styles, frames, media and forms on HTTPS pages), `ssl` (refused, expired or soon-expiring certificate, TLS 1.0/1.1; on the start page), `robots-txt` (blocks the site or Googlebot, blocks stylesheets or scripts Google needs, lines crawlers ignore, rules outside a group, no Sitemap line, long Crawl-delay, over 500 KB) and `sitemap`. Site-wide files are their own cells (`sitemap`, `robots`). HTTPS, mixed content and certificates are unit-tested only: the local test sites are plain HTTP |
| AI bees: title match, thin or duplicate content, alt text, rewrites | ✅ | `engine/aiskill/website.go`: `title-match`, `thin-content` (MinHash near-duplicates from the crawler, compared again on re-check; index pages that are mostly links skip the thin check), `alt-text` (vision, up to 4 images a page) and `rewrites` (ready-to-paste title, description, h1). Each checks for free whether a page needs the model. Test site 11 (`garden`) plants one issue per kind. Scored 7 Dec 2026 on garden, trail, bakery and agency: 37 of 38 found (97%), 0 false alarms, $0.016 a page with the queen verifying. The one miss was a rule-bee wording problem (an empty meta description reported as missing, so the queen rejected it); after the fix bakery scores 11 of 11. The other 7 sites have not been scored with the AI bees yet |
| Queen grouping, ranking, explanations | ✅ | `engine/report` groups and ranks. The queen verifies |
| Queen explanations in Bangla | 🟡 | Chat and the broadcast language support `bn`. Not checked for reports |
| Fix packs for every finding type | 🟡 | Ready-to-paste meta descriptions only. No optimised images, Apache/Nginx rules or message to the host |

**Done when** all categories meet the targets, a 50-page site takes no more than 10 minutes, and every finding has a fix pack: ❌ **not met.**

### Phase 3: Hosted live report and queen chat

| Item | Status | Where / gap |
|---|---|---|
| Live view: hive map, SSE, findings appearing live | ✅ | `api/live.go`, `web/`. It runs locally, so it isn't yet a public "enter a URL" page |
| Printable report | ✅ | `report.html` |
| Queen chat | ✅ | `POST /api/runs/{id}/chat` |
| Hosting, secrets management, backups | ❌ | |
| Private share links | ❌ | |
| Accounts with two-factor login; ownership verification | ❌ | Hosts are allowlisted by hand (`SWARM_ALLOWED_HOSTS`). The approval endpoints have no login |
| Rate limits; scheduled re-scans; alerts | ❌ | |
| "Useful" and "false alarm" buttons | ❌ | |
| Customer ID on every row and storage key (§12) | ❌ | |

## Work from later stages that's already built

| Built | v0.6 home | Recommendation |
|---|---|---|
| Mission YAML plug-ins, generic skill contract, re-broadcast, escalation ladder | Phase 4 (engine extraction) | **Keep.** It's already the base Mission 1 runs on. When we reach Phase 4, its "Done when" can be checked once test sets exist |
| `image-to-website` | Stage 2, Phases 5–6 | **Freeze.** Keep it working, add nothing until Gate 1 |
| Healing: fixes, bandages, policy, approve and re-check | Stage 3, Phase 7 | **Freeze, but keep the "report first" part for Mission 1.** v0.6 makes a WordPress plugin the healing path and requires one-click undo, which doesn't exist yet. Re-checking applied fixes fits v1's fix packs |
| `code-security` mission, `skills/codescan`, sandboxed fix branches | Not in v0.6 | **Decide:** add it to the plan as its own stage, or freeze it |
| `writing-check`, `dummy-text` | Not in v0.6 (demos) | Keep them as engine demos and tests. Don't build on them |

## What to do next, in order

1. ~~**Phase 0 test harness**~~ done: `testsets/`.
2. ~~**Scoring**~~ done: `go run ./engine/cmd/score` (`engine/testset`). Still to do: run it nightly or in CI and block a change when a metric drops.
3. ~~**Long-running skill workers**~~ done. Test-set scores unchanged, and skill time on the shop site went from 155 s to 120 s (runs 5 and 8).
4. ~~**Fill in the Phase 1 rule bees**~~ done: 29 of 29 planted issues and 0 false alarms (runs 9–11). The test set was written before these bees, but by the same hand, so the next step is to grow it towards the plan's 10 sites and 100+ issues, with variations the bees were not built against.
5. **Phase 2 (started 7 Dec 2026):** ~~sitemap~~, ~~the remaining rule bees~~ and ~~the AI bees~~ done. Next: fix packs, measured against the test set at each step (`go run ./engine/cmd/score -phase 2`, 3 sites at a time by default).
6. **README:** switch to v0.6 phase numbers, and mark code security, image to website and healing as ahead of plan or frozen.

## Decisions for the team

- Is code security in the plan, and if so, where?
- Freeze image to website and healing until their gates, or keep maintaining them?
- Plan §18: Bangla reports in Phase 2 or Phase 3?
