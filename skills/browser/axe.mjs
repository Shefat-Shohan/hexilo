// axe skill: loads the page in headless Chromium and runs axe-core's WCAG 2.1
// A/AA rules. Only "violations" are reported: axe puts anything it cannot
// decide (e.g. text over a background image) in "incomplete", which we skip.
import puppeteer from 'puppeteer-core';
import axe from 'axe-core';
import { axeFindings, CHROME_FLAGS, CHROME_PATH, main, readCell, writeFindings } from './common.mjs';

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

  const findings = axeFindings(results);
  writeFindings(findings);
});
