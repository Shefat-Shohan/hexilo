// axe skill: loads the page in headless Chromium and runs axe-core's WCAG 2.1
// A/AA rules. Only "violations" are reported: axe puts anything it cannot
// decide (e.g. text over a background image) in "incomplete", which we skip.
import puppeteer from 'puppeteer-core';
import axe from 'axe-core';
import { CHROME_FLAGS, CHROME_PATH, clip, main, readCell, writeFindings } from './common.mjs';

const SEVERITY = { critical: 'high', serious: 'medium', moderate: 'low', minor: 'info' };

// Rules with known edge cases get a little less confidence, so the queen looks closer.
const SOFTER = new Set(['color-contrast', 'region', 'landmark-one-main']);

main('axe', async () => {
  const { url } = readCell();
  const browser = await puppeteer.launch({ executablePath: CHROME_PATH, headless: true, args: CHROME_FLAGS });
  let results;
  try {
    const page = await browser.newPage();
    await page.setBypassCSP(true); // the page's CSP would block the injected axe script
    await page.setViewport({ width: 1280, height: 900 });
    const resp = await page.goto(url, { waitUntil: 'networkidle2', timeout: 45000 });
    if (resp && !resp.ok()) throw new Error(`page answered ${resp.status()}`);
    await page.addScriptTag({ content: axe.source });
    results = await page.evaluate(() =>
      window.axe.run(document, {
        runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] },
        resultTypes: ['violations'],
      }),
    );
  } finally {
    await browser.close();
  }

  const findings = results.violations.map((v) => {
    const nodes = v.nodes ?? [];
    // axe's own message per element carries the measurements (e.g. contrast
    // ratio and colours), so the queen can check the claim.
    const evidence = nodes.slice(0, 5).map((n) => {
      const why = [...(n.any ?? []), ...(n.all ?? []), ...(n.none ?? [])].map((c) => c.message).filter(Boolean)[0];
      return `${clip((n.target ?? []).join(' '), 100)}: ${clip(n.html, 140)}${why ? ` (${clip(why, 220)})` : ''}`;
    });
    if (nodes.length > 5) evidence.push(`…and ${nodes.length - 5} more elements`);
    const wcag = (v.tags ?? []).filter((t) => /^wcag\d/.test(t)).join(', ');
    return {
      severity: SEVERITY[v.impact] ?? 'low',
      title: v.help,
      evidence,
      suggested_fix: clip(`${v.description}. ${nodes[0]?.failureSummary ?? ''} More: ${v.helpUrl}${wcag ? ` (${wcag})` : ''}`, 1000),
      confidence: SOFTER.has(v.id) ? 0.75 : 0.9,
    };
  });
  writeFindings(findings);
});
