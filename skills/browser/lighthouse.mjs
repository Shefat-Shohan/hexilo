// lighthouse skill: loads the page in headless Chromium (Lighthouse mobile
// defaults: simulated slow 4G and a mid-range phone) and reports speed and
// the SEO checks that seo-tags does not already cover.
//
// The performance score swings with the host's CPU (two browsers on one core
// can turn 100 into 80), so speed is judged on Core Web Vitals thresholds
// instead: largest contentful paint and layout shift, which depend mostly on
// the page and the simulated network. Total blocking time is CPU-bound, so it
// only counts when Lighthouse's own CPU benchmark says the machine was not
// starved.
import lighthouse from 'lighthouse';
import * as chromeLauncher from 'chrome-launcher';
import { CHROME_FLAGS, CHROME_PATH, cellUrl, clip, serve } from './common.mjs';

// Covered by the seo-tags builtin (title, description, viewport, noindex) or
// by the crawler (status codes): skipped here so the queen doesn't merge duplicates.
// image-alt is an accessibility rule: the axe skill reports it.
const SEO_SKIP = new Set(['document-title', 'meta-description', 'viewport', 'is-crawlable', 'http-status-code', 'structured-data', 'image-alt']);

const SEO_SEVERITY = { canonical: 'medium', 'robots-txt': 'medium', hreflang: 'low', 'link-text': 'low', 'crawlable-anchors': 'low' };

const METRICS = ['first-contentful-paint', 'largest-contentful-paint', 'total-blocking-time', 'cumulative-layout-shift', 'speed-index'];

// Core Web Vitals "needs improvement" and "poor" limits (web.dev); TBT stands in for INP in a lab test.
const LCP_MS = [2500, 4000];
const TBT_MS = [300, 600];
const CLS = [0.1, 0.25];
// Lighthouse's benchmark is about 1000-2000 on a normal machine; below this the CPU was busy.
const MIN_BENCHMARK = 800;
// JavaScript execution time (Lighthouse bootup-time) below which TBT is ignored.
const MIN_SCRIPT_MS = 500;

// Evidence the queen can check: what the file is, how big, what is wasted.
const kb = (n) => (n >= 1048576 ? `${(n / 1048576).toFixed(1)} MB` : `${Math.round(n / 1024)} KB`);
function describeItem(it) {
  const parts = [clip(it.url ?? it.node?.snippet ?? JSON.stringify(it), 160)];
  if (typeof it.totalBytes === 'number') parts.push(`size ${kb(it.totalBytes)}`);
  if (typeof it.wastedBytes === 'number' && it.wastedBytes > 0) parts.push(`${kb(it.wastedBytes)} could be saved`);
  if (typeof it.wastedMs === 'number' && it.wastedMs > 0) parts.push(`delays the page ${Math.round(it.wastedMs)} ms`);
  if (typeof it.protocol === 'string') parts.push(`served over ${it.protocol}`);
  return parts.join(', ');
}

const level = (v, [warn, poor]) => (v > poor ? 2 : v > warn ? 1 : 0);
const secs = (ms) => `${(ms / 1000).toFixed(1)} s`;

// One Chrome for all the cells this worker is sent; Lighthouse resets the
// page's storage before each run. A Chrome that died is started again.
let chrome;
async function getChrome() {
  if (!chrome || (chrome.process && chrome.process.exitCode !== null)) {
    chrome = await chromeLauncher.launch({ chromePath: CHROME_PATH, chromeFlags: CHROME_FLAGS, logLevel: 'silent' });
  }
  return chrome;
}

serve('lighthouse', async (cell) => {
  const url = cellUrl(cell);
  const { port } = await getChrome();
  const result = await lighthouse(url, {
    port,
    output: 'json',
    logLevel: 'error',
    onlyCategories: ['performance', 'seo'],
    maxWaitForLoad: 45000,
  });
  const lhr = result?.lhr;
  if (!lhr) throw new Error('lighthouse returned no result');
  if (lhr.runtimeError) throw new Error(`lighthouse: ${lhr.runtimeError.code}: ${lhr.runtimeError.message}`);

  const findings = [];
  const audits = lhr.audits;

  const num = (id) => audits[id]?.numericValue;
  const lcp = num('largest-contentful-paint');
  const tbt = num('total-blocking-time');
  const cls = num('cumulative-layout-shift');
  const bench = lhr.environment?.benchmarkIndex ?? 0;
  const cpuOk = bench >= MIN_BENCHMARK;

  const evidence = METRICS.filter((id) => audits[id]?.displayValue).map((id) => `${audits[id].title}: ${audits[id].displayValue}`);
  const perf = lhr.categories.performance?.score;
  if (typeof perf === 'number') evidence.push(`Performance score: ${Math.round(perf * 100)}/100`);
  evidence.push(`Lighthouse mobile lab test (simulated slow 4G, mid-range phone; CPU benchmark ${Math.round(bench)})`);

  // Slow loading: the main content appears late, or the page is busy.
  // Blocking time only counts when the page's own scripts take real time: on a
  // page with little JavaScript it is the browser's start-up work, not the site.
  const jsMs = num('bootup-time') ?? 0;
  const lcpLevel = typeof lcp === 'number' ? level(lcp, LCP_MS) : 0;
  const tbtLevel = cpuOk && jsMs >= MIN_SCRIPT_MS && typeof tbt === 'number' ? level(tbt, TBT_MS) : 0;
  const slow = Math.max(lcpLevel, tbtLevel);
  if (slow > 0) {
    const why = lcpLevel >= tbtLevel ? `main content shows after ${secs(lcp)}` : `page is busy for ${secs(tbt)} while loading`;
    findings.push({
      severity: slow === 2 ? 'medium' : 'low',
      title: `Page is slow on mobile (${why})`,
      evidence,
      suggested_fix: 'Start with the biggest savings Lighthouse lists for this page (images, unused JavaScript, render-blocking files).',
      confidence: slow === 2 ? 0.85 : 0.7,
    });
  }

  const clsLevel = typeof cls === 'number' ? level(cls, CLS) : 0;
  if (clsLevel > 0) {
    const shifts = (audits['layout-shifts']?.details?.items ?? []).slice(0, 5).map((it) => clip(it.node?.snippet ?? it.node?.selector ?? '', 200)).filter(Boolean);
    findings.push({
      severity: clsLevel === 2 ? 'medium' : 'low',
      title: `Page layout jumps while loading (layout shift ${cls.toFixed(2)})`,
      evidence: shifts.length ? shifts : evidence,
      suggested_fix: 'Give images, videos, ads and embeds a fixed width and height (or aspect-ratio), and do not insert content above what is already shown.',
      confidence: clsLevel === 2 ? 0.85 : 0.7,
    });
  }

  if (slow > 0) {
    // The biggest opportunities, so the fix list says what to do.
    const opportunities = Object.values(audits)
      .filter((a) => a.details?.type === 'opportunity' && (a.details.overallSavingsMs ?? 0) >= 500 && a.score !== null && a.score < 0.9)
      .sort((a, b) => b.details.overallSavingsMs - a.details.overallSavingsMs)
      .slice(0, 3);
    for (const a of opportunities) {
      const items = (a.details.items ?? []).slice(0, 5).map(describeItem);
      findings.push({
        severity: 'low',
        title: `${a.title} (could save about ${(a.details.overallSavingsMs / 1000).toFixed(1)} s)`,
        evidence: items.length ? items : [clip(a.displayValue || a.description)],
        suggested_fix: clip(a.description, 600),
        confidence: 0.7,
      });
    }
  }

  for (const ref of lhr.categories.seo?.auditRefs ?? []) {
    const a = audits[ref.id];
    if (!a || SEO_SKIP.has(ref.id) || ref.weight === 0) continue;
    if (a.scoreDisplayMode !== 'binary' || a.score !== 0) continue;
    const items = (a.details?.items ?? []).slice(0, 5).map((it) => clip(it.href ?? it.url ?? it.node?.snippet ?? it.text ?? JSON.stringify(it), 200));
    findings.push({
      severity: SEO_SEVERITY[ref.id] ?? 'low',
      title: a.title,
      evidence: items.length ? items : [clip(a.explanation || a.displayValue || a.description)],
      suggested_fix: clip(a.description, 600),
      confidence: 0.8,
    });
  }

  return findings;
});
