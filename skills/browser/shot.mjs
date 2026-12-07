// shot: renders a generated site offline and measures it, for the
// image-to-website mission's render-and-compare loop.
//
// Input  /in/site/index.html (+ styles.css, assets/...): the assembled page
//        /in/job.json: {"width": 1280, "height": 900, "axe": true}
// Output /out/shot.png: a full-page screenshot at the design's width
//        /out/result.json: {"page_height", "sections": [{"id", "top", "height"}],
//                           "findings": [axe violations], "errors": [...]}
//
// The page is opened from file://: the container has no network, and any
// request that is not a local file is refused, so a page that links to the
// web looks exactly as it would offline.
import { readFileSync, writeFileSync } from 'node:fs';
import puppeteer from 'puppeteer-core';
import axe from 'axe-core';
import { AXE_RUN_OPTIONS, axeFindings, CHROME_FLAGS, CHROME_PATH, clip, main } from './common.mjs';

const MAX_HEIGHT = 16000;

main('shot', async () => {
  const job = JSON.parse(readFileSync('/in/job.json', 'utf8'));
  const width = Math.min(Math.max(Number(job.width) || 1280, 320), 2400);
  const height = Math.min(Math.max(Number(job.height) || 900, 300), 2000);
  const browser = await puppeteer.launch({ executablePath: CHROME_PATH, headless: true, args: [...CHROME_FLAGS, '--allow-file-access-from-files'] });
  const errors = [];
  try {
    const page = await browser.newPage();
    await page.setViewport({ width, height, deviceScaleFactor: 1 });
    await page.setRequestInterception(true);
    page.on('request', (req) => (req.url().startsWith('file:///in/site/') || req.url().startsWith('data:') ? req.continue() : req.abort()));
    page.on('pageerror', (e) => errors.push(clip(`script error: ${e.message}`, 200)));
    page.on('requestfailed', (r) => errors.push(clip(`not loaded: ${r.url()}`, 200)));
    await page.goto('file:///in/site/index.html', { waitUntil: 'load', timeout: 30000 });
    await page.evaluate(() => document.fonts.ready);

    const measured = await page.evaluate(() => ({
      page_height: Math.ceil(document.documentElement.scrollHeight),
      sections: [...document.querySelectorAll('[data-section]')].map((el) => {
        const r = el.getBoundingClientRect();
        return { id: Number(el.dataset.section), top: Math.round(r.top + window.scrollY), height: Math.round(r.height) };
      }),
    }));
    const shotHeight = Math.min(measured.page_height, MAX_HEIGHT);
    await page.setViewport({ width, height: Math.max(shotHeight, 1), deviceScaleFactor: 1 });
    await page.screenshot({ path: '/out/shot.png', clip: { x: 0, y: 0, width, height: Math.max(shotHeight, 1) } });

    let findings = [];
    if (job.axe) {
      await page.setViewport({ width, height, deviceScaleFactor: 1 });
      await page.addScriptTag({ content: axe.source });
      const results = await page.evaluate((opts) => window.axe.run(document, opts), AXE_RUN_OPTIONS);
      findings = axeFindings(results);
      // Which sections each problem is in, so the engine can send it back
      // to those sections' builders.
      const sections = await page.evaluate(
        (targets) =>
          targets.map((ts) => [
            ...new Set(
              ts
                .map((t) => {
                  try {
                    return document.querySelector(t)?.closest('[data-section]')?.getAttribute('data-section');
                  } catch {
                    return null;
                  }
                })
                .filter(Boolean),
            ),
          ]),
        results.violations.map((v) => (v.nodes ?? []).map((n) => (n.target ?? [])[0]).filter((t) => typeof t === 'string')),
      );
      findings = findings.map((f, i) => ({ ...f, sections: (sections[i] ?? []).map(Number) }));
    }
    writeFileSync('/out/result.json', JSON.stringify({ ...measured, findings, errors: errors.slice(0, 20) }));
  } finally {
    await browser.close();
  }
});
