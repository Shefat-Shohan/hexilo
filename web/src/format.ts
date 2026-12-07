// Small display helpers.

export function shortKey(key: string): string {
  try {
    const u = new URL(key);
    return u.pathname + u.search;
  } catch {
    return key;
  }
}

export function usd(n: number): string {
  if (n === 0) return "$0";
  return n < 0.01 ? `$${n.toFixed(4)}` : `$${n.toFixed(2)}`;
}

export function duration(fromIso?: string, toIso?: string): string {
  if (!fromIso) return "–";
  const ms = (toIso ? new Date(toIso).getTime() : Date.now()) - new Date(fromIso).getTime();
  const s = Math.max(0, Math.round(ms / 1000));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${s % 60}s`;
  return `${Math.floor(m / 60)}h ${m % 60}m`;
}

export function ago(iso: string): string {
  const s = Math.round((Date.now() - new Date(iso).getTime()) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString();
}

/** "host/run7/bee3" -> "bee3" */
export function beeName(bee: string | null): string {
  return bee ? bee.slice(bee.lastIndexOf("/") + 1) : "";
}

export const STATE_LABEL: Record<string, string> = {
  pending: "Waiting",
  scanning: "Bee working",
  suspected: "Possible issues",
  clean: "Healthy",
  issue: "Confirmed issues",
  error: "Could not check",
  bandaged: "Bandaged",
  fix_ready: "Fix ready",
  healed: "Healed",
};
