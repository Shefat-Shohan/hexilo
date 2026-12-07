// render: loads a batch of pages in headless Chromium and saves the DOM after
// JavaScript has run, so the crawler can see pages built by React, Vue, etc.
//
// Input  /in/job.json: {"urls": [...], "delay_ms": 1000, "timeout_ms": 30000, "user_agent": "..."}
// Output /out/index.json: [{"url", "final_url", "status", "file", "error"}]
//        /out/pages/<n>.html: the rendered HTML
//
// The Go crawler decides what to load (robots.txt, same host, page limits);
// this script only loads what it is given, one page at a time, waiting
// delay_ms between pages. Images, media and fonts are not downloaded: links
// don't depend on them, and it keeps the load on the site low.
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import puppeteer from 'puppeteer-core';
import { CHROME_FLAGS, CHROME_PATH, main } from './common.mjs';

const MAX_HTML = 5 * 1024 * 1024;
const BLOCKED = new Set(['image', 'media', 'font']);

main('render', async () => {
  const job = JSON.parse(readFileSync('/in/job.json', 'utf8'));
  const urls = (job.urls ?? []).filter((u) => /^https?:\/\//i.test(u));
  const delay = Math.max(0, Number(job.delay_ms) || 1000);
  const timeout = Math.min(Math.max(Number(job.timeout_ms) || 30000, 5000), 60000);
  mkdirSync('/out/pages', { recursive: true });

  const browser = await puppeteer.launch({ executablePath: CHROME_PATH, headless: true, args: CHROME_FLAGS });
  const ua = job.user_agent ? `${(await browser.userAgent()).replace('HeadlessChrome', 'Chrome')} ${job.user_agent}` : undefined;
  const index = [];
  try {
    for (let i = 0; i < urls.length; i++) {
      if (i > 0) await new Promise((r) => setTimeout(r, delay));
      const entry = { url: urls[i] };
      const page = await browser.newPage();
      try {
        if (ua) await page.setUserAgent(ua);
        await page.setViewport({ width: 1280, height: 900 });
        await page.setRequestInterception(true);
        page.on('request', (req) => (BLOCKED.has(req.resourceType()) ? req.abort() : req.continue()));
        const resp = await page.goto(urls[i], { waitUntil: 'networkidle2', timeout });
        entry.status = resp ? resp.status() : 0;
        entry.final_url = page.url();
        let html = await page.content();
        if (html.length > MAX_HTML) html = html.slice(0, MAX_HTML);
        entry.file = `pages/${i + 1}.html`;
        writeFileSync(`/out/${entry.file}`, html);
      } catch (err) {
        entry.error = String(err?.message ?? err).slice(0, 300);
      } finally {
        await page.close().catch(() => {});
      }
      index.push(entry);
    }
  } finally {
    await browser.close();
  }
  writeFileSync('/out/index.json', JSON.stringify(index));
});
