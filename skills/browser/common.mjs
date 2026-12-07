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

// ---------- axe-core results as findings (axe.mjs, shot.mjs) ----------

const AXE_SEVERITY = { critical: 'high', serious: 'medium', moderate: 'low', minor: 'info' };

// Rules with known edge cases get a little less confidence, so the queen looks closer.
const SOFTER = new Set(['color-contrast', 'region', 'landmark-one-main']);

export function axeFindings(results) {
  return results.violations.map((v) => {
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
      severity: AXE_SEVERITY[v.impact] ?? 'low',
      title: v.help,
      evidence,
      suggested_fix: clip(`${v.description}. ${nodes[0]?.failureSummary ?? ''} More: ${v.helpUrl}${wcag ? ` (${wcag})` : ''}`, 1000),
      confidence: SOFTER.has(v.id) ? 0.75 : 0.9,
    };
  });
}

export const AXE_RUN_OPTIONS = {
  runOnly: { type: 'tag', values: ['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'] },
  resultTypes: ['violations'],
};
