// axe skill: loads the page in headless Chromium and runs axe-core's WCAG 2.1
// A/AA rules. Only "violations" are reported: axe puts anything it cannot
// decide (e.g. text over a background image) in "incomplete", which we skip.
//
// Runs as a long-running worker: one Chromium for all the cells it is sent,
// with a fresh browser context (no cookies, storage or cache) per page.
import puppeteer from 'puppeteer-core';
import axe from 'axe-core';
import { AXE_RUN_OPTIONS, axeFindings, CHROME_FLAGS, CHROME_PATH, cellUrl, serve } from './common.mjs';

let browser;
async function getBrowser() {
  if (!browser || !browser.connected) {
    browser = await puppeteer.launch({ executablePath: CHROME_PATH, headless: true, args: CHROME_FLAGS });
  }
  return browser;
}

serve('axe', async (cell) => {
  const url = cellUrl(cell);
  const context = await (await getBrowser()).createBrowserContext();
  let results;
  try {
    const page = await context.newPage();
    await page.setBypassCSP(true); // the page's CSP would block the injected axe script
    await page.setViewport({ width: 1280, height: 900 });
    const resp = await page.goto(url, { waitUntil: 'networkidle2', timeout: 45000 });
    if (resp && !resp.ok()) throw new Error(`page answered ${resp.status()}`);
    await page.addScriptTag({ content: axe.source });
    results = await page.evaluate((opts) => window.axe.run(document, opts), AXE_RUN_OPTIONS);
  } finally {
    await context.close().catch(() => {});
  }
  return axeFindings(results);
});
