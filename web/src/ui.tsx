import type { ReactNode } from "react";
import type { Finding, FixItem, RunState, Severity } from "./api";
import { shortKey } from "./format";

const SEV_STYLE: Record<Severity, string> = {
  critical: "bg-red-500/20 text-red-300 ring-red-500/40",
  high: "bg-red-500/15 text-red-300 ring-red-500/30",
  medium: "bg-orange-500/15 text-orange-300 ring-orange-500/30",
  low: "bg-yellow-500/10 text-yellow-200 ring-yellow-500/25",
  info: "bg-zinc-500/15 text-zinc-300 ring-zinc-500/30",
};

export function SeverityBadge({ severity }: { severity: Severity }) {
  return (
    <span className={`rounded px-1.5 py-0.5 text-[11px] font-medium uppercase tracking-wide ring-1 ring-inset ${SEV_STYLE[severity]}`}>
      {severity}
    </span>
  );
}

const RUN_STYLE: Record<RunState, string> = {
  queued: "text-zinc-300 bg-zinc-700/40",
  mapping: "text-sky-300 bg-sky-500/15",
  scanning: "text-amber-300 bg-amber-500/15",
  verifying: "text-violet-300 bg-violet-500/15",
  healing: "text-teal-300 bg-teal-500/15",
  completed: "text-emerald-300 bg-emerald-500/15",
  failed: "text-red-300 bg-red-500/15",
};

export function RunStateBadge({ state }: { state: RunState }) {
  const active = state === "mapping" || state === "scanning" || state === "verifying" || state === "healing";
  return (
    <span className={`inline-flex items-center gap-1.5 rounded-full px-2 py-0.5 text-xs font-medium ${RUN_STYLE[state]}`}>
      {active && <span className="h-1.5 w-1.5 animate-pulse rounded-full bg-current" />}
      {state}
    </span>
  );
}

export function Panel({ title, right, children, className = "" }: { title?: ReactNode; right?: ReactNode; children: ReactNode; className?: string }) {
  return (
    <section className={`rounded-xl border border-zinc-800 bg-zinc-900/60 ${className}`}>
      {(title || right) && (
        <header className="flex items-center justify-between gap-3 border-b border-zinc-800 px-4 py-2.5">
          <h2 className="text-sm font-medium text-zinc-200">{title}</h2>
          {right}
        </header>
      )}
      <div className="p-4">{children}</div>
    </section>
  );
}

export function Metric({ label, value, sub, tone = "" }: { label: string; value: ReactNode; sub?: ReactNode; tone?: string }) {
  return (
    <div className="rounded-xl border border-zinc-800 bg-zinc-900/60 px-4 py-3">
      <div className="text-xs text-zinc-500">{label}</div>
      <div className={`mt-1 text-2xl font-semibold tabular-nums ${tone}`}>{value}</div>
      {sub && <div className="mt-0.5 text-xs text-zinc-500">{sub}</div>}
    </div>
  );
}

const VERDICT: Record<Finding["state"], { label: string; style: string }> = {
  confirmed: { label: "Confirmed", style: "text-red-300" },
  rejected: { label: "Rejected as false alarm", style: "text-zinc-400" },
  merged: { label: "Merged as duplicate", style: "text-zinc-400" },
  suspected: { label: "Waiting for the queen", style: "text-amber-300" },
};

export function FindingCard({ f, children }: { f: Finding; children?: ReactNode }) {
  const v = VERDICT[f.state];
  const dim = f.state === "rejected" || f.state === "merged";
  return (
    <article className={`rounded-lg border border-zinc-800 bg-zinc-950/60 p-3 ${dim ? "opacity-60" : ""}`}>
      <div className="flex flex-wrap items-center gap-2">
        <SeverityBadge severity={f.severity} />
        <span className="font-mono text-[11px] text-zinc-500">{f.skill}</span>
        {!!f.broadcast_version && (
          <span className="rounded bg-amber-400/10 px-1.5 font-mono text-[10px] text-amber-300/80" title="The queen's broadcast version the bee worked under">
            v{f.broadcast_version}
          </span>
        )}
        <span className={`ml-auto text-xs ${v.style}`}>{v.label}</span>
      </div>
      <h3 className="mt-1.5 text-sm font-medium text-zinc-100">{f.title}</h3>
      {f.evidence.length > 0 && (
        <ul className="mt-2 space-y-1">
          {f.evidence.slice(0, 6).map((e, i) => (
            <li key={i} className="break-words rounded bg-zinc-900 px-2 py-1 font-mono text-[11px] leading-relaxed text-zinc-400">
              {e}
            </li>
          ))}
          {f.evidence.length > 6 && <li className="text-[11px] text-zinc-500">…{f.evidence.length - 6} more</li>}
        </ul>
      )}
      {f.suggested_fix && (
        <p className="mt-2 text-xs leading-relaxed text-zinc-300">
          <span className="text-zinc-500">Fix: </span>
          {f.suggested_fix}
        </p>
      )}
      {f.verdict_reason && (
        <p className="mt-2 border-t border-zinc-800 pt-2 text-xs leading-relaxed text-zinc-400">
          <span className="text-zinc-500">{verifier(f.verified_by)}: </span>
          {f.verdict_reason}
          <span className="ml-1 text-zinc-600">({Math.round(f.confidence * 100)}% bee confidence)</span>
        </p>
      )}
      {children}
    </article>
  );
}

function verifier(by?: string) {
  if (by?.startsWith("queen")) return "Queen";
  if (by?.startsWith("broadcast")) return `Ignored by broadcast ${by.slice(10)}`;
  return "Rules";
}

// Page chips in the fix list take the colour of their fix's state.
const CHIP: Record<string, string> = {
  "": "bg-zinc-800 text-zinc-300",
  proposed: "bg-indigo-500/20 text-indigo-200",
  approved: "bg-sky-500/20 text-sky-200",
  applied: "bg-sky-500/20 text-sky-200",
  healed: "bg-teal-500/20 text-teal-200",
  failed: "bg-red-500/20 text-red-200",
  declined: "bg-zinc-800 text-zinc-500 line-through",
};

export function FixCard({ item, onOpen }: { item: FixItem; onOpen: (cellKey: string) => void }) {
  return (
    <article className="rounded-lg border border-zinc-800 bg-zinc-950/60 p-3">
      <div className="flex items-center gap-2">
        <span className="w-6 text-right font-mono text-xs text-zinc-500">#{item.rank}</span>
        <SeverityBadge severity={item.severity} />
        <span className="font-mono text-[11px] text-zinc-500">{item.skill}</span>
        <span className="ml-auto text-xs text-zinc-400">
          {item.cell_count} cell{item.cell_count === 1 ? "" : "s"}
          {item.healed > 0 && <span className="text-teal-300"> · {item.healed} healed</span>}
        </span>
      </div>
      <h3 className="mt-1.5 pl-8 text-sm font-medium text-zinc-100">{item.title}</h3>
      {item.suggested_fix && <p className="mt-1 pl-8 text-xs leading-relaxed text-zinc-400">{item.suggested_fix}</p>}
      <div className="mt-2 flex flex-wrap gap-1.5 pl-8">
        {item.occurrences.slice(0, 12).map((o) => (
          <button
            key={o.finding_id}
            onClick={() => onOpen(o.cell)}
            className={`rounded px-1.5 py-0.5 font-mono text-[11px] hover:brightness-125 ${CHIP[o.fix?.state ?? ""] ?? CHIP[""]}`}
            title={(o.fix ? `${o.fix.action}: ${o.fix.state}. ` : "") + (o.evidence[0] ?? o.title)}
          >
            {o.fix?.state === "healed" && "✓ "}
            {shortKey(o.cell)}
          </button>
        ))}
        {item.occurrences.length > 12 && <span className="text-[11px] text-zinc-500">+{item.occurrences.length - 12}</span>}
      </div>
    </article>
  );
}
