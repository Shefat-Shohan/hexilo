// Shared helpers for the browser skills. lighthouse and axe run as long-running
// workers (serve); render and shot are one-off jobs (main): they read /in,
// write /out and exit non-zero on failure.
import { createInterface } from 'node:readline';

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

// cellUrl returns the page URL a cell names, refusing anything but http(s).
export function cellUrl(cell) {
  const url = cell?.context?.url;
  if (typeof url !== 'string') throw new Error('cell.context.url is missing');
  const u = new URL(url);
  if (u.protocol !== 'http:' && u.protocol !== 'https:') throw new Error(`refusing ${u.protocol} url`);
  return u.toString();
}

// serve runs a skill as a long-running worker (engine/skill/worker.go): one
// JSON request per stdin line ({"id", "cell", "content"}), one response per
// stdout line prefixed "@swarm ", one cell at a time, until stdin closes.
// check(cell) returns the cell's findings.
export function serve(name, check) {
  // stdout carries only responses: everything libraries log goes to stderr.
  const write = process.stdout.write.bind(process.stdout);
  console.log = console.info = console.debug = (...args) => console.error(...args);
  const respond = (msg) => write(`@swarm ${JSON.stringify(msg)}\n`);

  const rl = createInterface({ input: process.stdin, crlfDelay: Infinity });
  let queue = Promise.resolve();
  rl.on('line', (line) => {
    queue = queue.then(async () => {
      let id = -1;
      try {
        const req = JSON.parse(line);
        id = req.id;
        respond({ id, findings: await check(req.cell) });
      } catch (err) {
        console.error(`${name}: ${err?.stack || err}`);
        respond({ id, error: String(err?.message || err) });
      }
    });
  });
  rl.on('close', () => queue.then(() => process.exit(0)));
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
