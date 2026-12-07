// Shared helpers for the browser skills. Contract: read /in/cell.json, write
// /out/findings.json, exit non-zero on failure (the cell is marked error).
import { readFileSync, writeFileSync } from 'node:fs';

// Chromium runs inside the skill container, which is the sandbox: the
// container has no capabilities, a non-root user and resource limits.
export const CHROME_FLAGS = [
  '--headless=new',
  '--no-sandbox',
  '--disable-dev-shm-usage', // /dev/shm is 64 MB in a container
  '--disable-gpu',
  '--no-first-run',
  '--no-default-browser-check',
  '--disable-extensions',
  '--mute-audio',
];

export const CHROME_PATH = process.env.CHROME_PATH || '/usr/bin/chromium';

export function readCell() {
  const cell = JSON.parse(readFileSync('/in/cell.json', 'utf8'));
  const url = cell?.context?.url;
  if (typeof url !== 'string') throw new Error('cell.context.url is missing');
  const u = new URL(url);
  if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Error(`refusing ${u.protocol} url`);
  return { cell, url: u.toString() };
}

export function writeFindings(findings) {
  writeFileSync('/out/findings.json', JSON.stringify(findings));
}

export function main(name, fn) {
  fn().then(
    () => process.exit(0),
    (err) => {
      console.error(`${name}: ${err?.stack || err}`);
      process.exit(1);
    },
  );
}

export function clip(s, n = 300) {
  s = String(s ?? '').replace(/\s+/g, ' ').trim();
  return s.length > n ? s.slice(0, n) + '…' : s;
}
