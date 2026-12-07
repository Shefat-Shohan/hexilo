import { useEffect, useMemo, useRef, useState } from "react";
import { api, type Escalation, type Finding, type Fix, type LogLine, type Report, SEVERITY_RANK } from "./api";
import FixBlock from "./FixBlock";
import { duration, STATE_LABEL, usd } from "./format";
import HiveMap, { Legend, STATE_COLOR } from "./HiveMap";
import QueenPanel from "./QueenPanel";
import SitePanel, { isImageRun, SectionDetail } from "./SitePanel";
import { FindingCard, FixCard, Metric, Panel, RunStateBadge } from "./ui";
import { useRunStream } from "./useRunStream";

export default function RunView({ runId }: { runId: number }) {
  const live = useRunStream(runId);
  const { run, cells } = live;
  const [selected, setSelected] = useState<number | null>(null);
  const [, tick] = useState(0);

  // Re-render each second for the elapsed timer while the run is active.
  const active = run && run.state !== "completed" && run.state !== "failed";
  useEffect(() => {
    if (!active) return;
    const id = setInterval(() => tick((n) => n + 1), 1000);
    return () => clearInterval(id);
  }, [active]);

  const totals = useMemo(() => {
    const t = { done: 0, scanning: 0, suspected: 0, confirmed: 0, rejected: 0, merged: 0, issueCells: 0, errors: 0 };
    for (const c of cells) {
      if (c.state !== "pending" && c.state !== "scanning") t.done++;
      if (c.state === "scanning") t.scanning++;
      if (c.confirmed > 0) t.issueCells++;
      if (c.state === "error") t.errors++;
      t.suspected += c.suspected;
      t.confirmed += c.confirmed;
      t.rejected += c.rejected;
      t.merged += c.merged;
    }
    return t;
  }, [cells]);

  // The report reloads when the run completes and whenever a fix changes.
  const [report, setReport] = useState<Report | null>(null);
  useEffect(() => {
    if (run?.state !== "completed") return;
    const t = setTimeout(() => api.report(runId).then(setReport).catch(() => setReport(null)), live.fixTick ? 400 : 0);
    return () => clearTimeout(t);
  }, [run?.state, runId, live.fixTick]);

  const selectedCell = selected !== null ? cells.find((c) => c.id === selected) : undefined;
  const openByKey = (key: string) => {
    const c = cells.find((x) => x.key === key);
    if (c) setSelected(c.id);
  };

  if (live.error && !run) {
    return <p className="text-red-300">{live.error}</p>;
  }
  if (!run) return <p className="text-zinc-500">Connecting…</p>;

  const progress = cells.length ? Math.round((totals.done / cells.length) * 100) : 0;
  const budget = run.budget_usd > 0 ? `of ${usd(run.budget_usd)} budget` : "no budget cap";

  return (
    <div className="flex flex-col gap-5">
      <header className="flex flex-wrap items-center gap-3">
        <a href="#/" className="text-sm text-zinc-500 hover:text-zinc-300">
          ← Runs
        </a>
        <h1 className="text-xl font-semibold tracking-tight">
          Run #{run.id} <span className="font-normal text-zinc-400">· {run.mission}</span>
        </h1>
        <RunStateBadge state={run.state} />
        {!live.connected && active && <span className="text-xs text-amber-300">reconnecting…</span>}
        {run.budget_exhausted && <span className="text-xs text-amber-300">LLM budget reached: rules only from here</span>}
      </header>
      {run.error && <p className="rounded-lg border border-red-900 bg-red-950/40 px-3 py-2 text-sm text-red-200">{run.error}</p>}

      <div className="grid grid-cols-2 gap-3 md:grid-cols-3 xl:grid-cols-6">
        <Metric label="Cells checked" value={`${totals.done}/${cells.length}`} sub={`${progress}%${totals.scanning ? ` · ${totals.scanning} bees working` : ""}`} />
        <Metric label="To verify" value={totals.suspected} sub="possible issues" tone={totals.suspected ? "text-orange-300" : ""} />
        <Metric label="Confirmed" value={totals.confirmed} sub={`on ${totals.issueCells} cells`} tone={totals.confirmed ? "text-red-300" : ""} />
        <Metric label="False alarms" value={totals.rejected + totals.merged} sub={`${totals.rejected} rejected · ${totals.merged} merged`} />
        <Metric label="LLM cost" value={usd(run.cost_usd)} sub={budget} />
        <Metric label="Elapsed" value={duration(run.started_at ?? run.created_at, run.finished_at)} sub={totals.errors ? `${totals.errors} cells could not be checked` : undefined} />
      </div>
      <div className="h-1 overflow-hidden rounded-full bg-zinc-800">
        <div className="h-full bg-amber-400 transition-[width] duration-500" style={{ width: `${progress}%` }} />
      </div>

      <div className="grid grid-cols-1 gap-5 lg:grid-cols-[minmax(0,1fr)_380px]">
        <Panel title="Hive map">
          <HiveMap cells={cells} changed={live.changed} selected={selected} onSelect={setSelected} />
          <div className="mt-3 border-t border-zinc-800 pt-3">
            <Legend />
          </div>
        </Panel>
        <div className="flex min-h-0 flex-col gap-5">
          {selectedCell ? (
            <CellPanel runId={runId} cell={selectedCell} fixVersion={live.fixCells.get(selectedCell.id) ?? 0} onClose={() => setSelected(null)} />
          ) : (
            <Panel title="Cell">
              <p className="text-sm text-zinc-500">Click a cell on the map to see what the bees found and what the queen decided.</p>
            </Panel>
          )}
          <LogPanel lines={live.log} active={!!active} />
        </div>
      </div>

      {isImageRun(cells) && <SitePanel runId={runId} state={run.state} cells={cells} onSelect={setSelected} />}

      <QueenPanel
        runId={runId}
        state={run.state}
        brainTick={live.brainTick}
        chatTick={live.chatTick}
        focus={selectedCell ? { id: selectedCell.id, key: selectedCell.key } : undefined}
      />

      {report && report.fix_list.length > 0 && <HealingPanel runId={runId} report={report} fixTick={live.fixTick} />}

      {report && report.fix_list.length > 0 && (
        <Panel
          title={`Fix list · ${report.summary.fixes} fixes for ${report.summary.confirmed} confirmed findings`}
          right={<span className="text-xs text-zinc-500">ranked by severity, then pages affected</span>}
        >
          <div className="grid gap-2.5 xl:grid-cols-2">
            {report.fix_list.map((f) => (
              <FixCard key={f.rank} item={f} onOpen={openByKey} />
            ))}
          </div>
        </Panel>
      )}
      {run.state === "completed" && report && report.fix_list.length === 0 && (
        <Panel>
          <p className="text-sm text-emerald-300">No confirmed issues. The hive is healthy.</p>
        </Panel>
      )}
      {run.state === "completed" && <ReportLinks runId={runId} />}
    </div>
  );
}

function CellPanel({
  runId,
  cell,
  fixVersion,
  onClose,
}: {
  runId: number;
  cell: ReturnType<typeof useRunStream>["cells"][number];
  fixVersion: number;
  onClose: () => void;
}) {
  const [findings, setFindings] = useState<Finding[] | null>(null);
  const [fixes, setFixes] = useState<Fix[]>([]);
  const [escalations, setEscalations] = useState<Escalation[]>([]);
  const [err, setErr] = useState<string | null>(null);
  const [reload, setReload] = useState(0);
  // Reload whenever the cell's state, counts or fixes change.
  const version = `${cell.state}:${cell.suspected}:${cell.confirmed}:${cell.rejected}:${cell.merged}:${fixVersion}:${reload}`;
  useEffect(() => {
    let cancelled = false;
    Promise.all([api.cellFindings(runId, cell.id), api.fixes(runId, cell.id), api.escalations(runId, cell.id).catch(() => [])])
      .then(([f, x, e]) => !cancelled && (setFindings(f), setFixes(x), setEscalations(e), setErr(null)))
      .catch((e) => !cancelled && setErr(String(e.message ?? e)));
    return () => {
      cancelled = true;
    };
  }, [runId, cell.id, version]);
  const fixesOf = useMemo(() => {
    const m = new Map<number, Fix[]>();
    for (const x of fixes) m.set(x.finding_id, [...(m.get(x.finding_id) ?? []), x]);
    return m;
  }, [fixes]);

  const escalationOf = useMemo(() => new Map(escalations.filter((e) => e.finding_id).map((e) => [e.finding_id!, e] as const)), [escalations]);
  const loose = escalations.filter((e) => !e.finding_id);

  const sorted = useMemo(() => {
    const order = { confirmed: 0, suspected: 1, merged: 2, rejected: 3 };
    return (findings ?? []).slice().sort((a, b) => order[a.state] - order[b.state] || SEVERITY_RANK[b.severity] - SEVERITY_RANK[a.severity]);
  }, [findings]);

  const isURL = /^https?:\/\//.test(cell.key);
  return (
    <Panel
      title={
        <span className="flex items-center gap-2">
          <span className="inline-block h-2.5 w-2.5 rotate-45 rounded-[2px]" style={{ background: STATE_COLOR[cell.state] }} />
          {STATE_LABEL[cell.state]}
        </span>
      }
      right={
        <button onClick={onClose} className="text-xs text-zinc-500 hover:text-zinc-300" aria-label="Close cell">
          Close
        </button>
      }
    >
      <div className="mb-3 break-all font-mono text-xs text-zinc-300">
        {isURL ? (
          <a href={cell.key} target="_blank" rel="noopener noreferrer" className="hover:text-amber-300 hover:underline">
            {cell.key}
          </a>
        ) : (
          cell.key
        )}
      </div>
      {cell.round !== undefined && cell.round !== null && <SectionDetail runId={runId} cellId={cell.id} version={version} />}
      {cell.error && <p className="mb-3 rounded bg-fuchsia-950/40 px-2 py-1 text-xs text-fuchsia-200">{cell.error}</p>}
      {err && <p className="text-sm text-red-300">{err}</p>}
      {!findings && !err && <p className="text-sm text-zinc-500">Loading…</p>}
      {findings && findings.length === 0 && (
        <p className="text-sm text-zinc-500">{cell.state === "pending" || cell.state === "scanning" ? "Not checked yet." : "No findings on this cell."}</p>
      )}
      <div className="flex max-h-[520px] flex-col gap-2.5 overflow-y-auto pr-1">
        {sorted.map((f) => (
          <FindingCard key={f.id} f={f}>
            {escalationOf.has(f.id) && <EscalationNote e={escalationOf.get(f.id)!} />}
            {(fixesOf.get(f.id) ?? []).map((x) => (
              <FixBlock key={`${x.id}:${x.state}:${x.after.length}`} fix={x} onChanged={() => setReload((n) => n + 1)} />
            ))}
          </FindingCard>
        ))}
        {loose.length > 0 && (
          <div className="mt-1 space-y-2">
            <div className="text-[11px] uppercase tracking-wide text-zinc-500">Handed up, not reported</div>
            {loose.map((e) => (
              <div key={e.id} className="rounded-lg border border-zinc-800 bg-zinc-950/60 p-3 opacity-80">
                {e.finding && <h3 className="text-sm text-zinc-300">{e.finding.title}</h3>}
                <EscalationNote e={e} />
              </div>
            ))}
          </div>
        )}
      </div>
    </Panel>
  );
}

const ESC_STATE: Record<Escalation["state"], string> = {
  reported: "text-orange-300",
  dismissed: "text-zinc-400",
  unresolved: "text-amber-300",
};

// How a report went up the ladder: rule tool -> bee model -> queen.
function EscalationNote({ e }: { e: Escalation }) {
  const from = e.from_brain === "rule" ? `The ${e.skill} rule` : `The ${e.skill} bee`;
  return (
    <p className="mt-2 border-t border-zinc-800 pt-2 text-xs leading-relaxed text-zinc-400">
      <span className="text-zinc-500">Not sure: </span>
      {from} handed it up ({e.reason}).{" "}
      <span className={ESC_STATE[e.state]}>{e.state}</span>
      <span className="text-zinc-500"> by {e.decided_by}</span>
      {e.decision_reason && <>: {e.decision_reason}</>}
      <span className="ml-1 text-zinc-600">(broadcast v{e.broadcast_version})</span>
    </p>
  );
}

function HealingPanel({ runId, report, fixTick }: { runId: number; report: Report; fixTick: number }) {
  const h = report.summary.healing;
  const [ready, setReady] = useState(0);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState<string | null>(null);
  useEffect(() => {
    // Fixes "Approve all" would take: the engine applies them and they need no text.
    api
      .fixes(runId)
      .then((xs) => setReady(xs.filter((x) => x.state === "proposed" && x.apply === "auto" && x.after.trim() !== "").length))
      .catch(() => setReady(0));
  }, [runId, fixTick]);
  if (!h) return null; // a mission that doesn't heal
  const total = h.healed + h.waiting + h.in_progress + h.failed + h.declined;
  if (total === 0 && h.bandaged === 0) return null;
  const approveAll = async () => {
    setBusy(true);
    setMsg(null);
    try {
      const { approved } = await api.approveAll(runId);
      setMsg(`${approved} approved: applying and re-checking`);
    } catch (e) {
      setMsg(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <Panel
      title="Healing"
      right={
        ready > 0 && (
          <button
            onClick={approveAll}
            disabled={busy}
            className="rounded-md bg-teal-400 px-3 py-1 text-xs font-medium text-zinc-950 hover:bg-teal-300 disabled:opacity-50"
            title="Approve every fix the engine can apply itself. Fixes you apply on your own site, and text you still need to write, are left for you."
          >
            {busy ? "Approving…" : `Approve all (${ready})`}
          </button>
        )
      }
    >
      <div className="flex flex-wrap gap-x-6 gap-y-2 text-sm">
        <Stat n={h.healed} label="healed (re-check passed)" tone="text-teal-300" />
        <Stat n={h.waiting} label="waiting for you" tone="text-indigo-300" />
        <Stat n={h.in_progress} label="applying / re-checking" tone="text-sky-300" />
        <Stat n={h.failed} label="not healed yet" tone="text-red-300" />
        <Stat n={h.declined} label="declined" tone="text-zinc-400" />
        <Stat n={h.bandaged} label="bandages on" tone="text-sky-300" />
      </div>
      <p className="mt-2 text-xs text-zinc-500">
        Open a cell to review its fixes. Fixes for your website are changes you make yourself; press "I applied it" and a bee loads the page again to prove it.
      </p>
      {msg && <p className="mt-2 text-xs text-teal-200">{msg}</p>}
    </Panel>
  );
}

function Stat({ n, label, tone }: { n: number; label: string; tone: string }) {
  return (
    <span className="text-zinc-400">
      <span className={`mr-1 text-lg font-semibold tabular-nums ${n ? tone : "text-zinc-600"}`}>{n}</span>
      {label}
    </span>
  );
}

function ReportLinks({ runId }: { runId: number }) {
  return (
    <div className="flex flex-wrap items-center gap-3 text-xs text-zinc-500">
      <span>Report:</span>
      <a href={api.reportHTML(runId)} target="_blank" rel="noopener noreferrer" className="text-zinc-300 hover:text-amber-300 hover:underline">
        open (print or save as PDF from there)
      </a>
      <a href={api.reportHTML(runId, true)} className="text-zinc-300 hover:text-amber-300 hover:underline">
        download HTML
      </a>
      <a href={`/api/runs/${runId}/report`} target="_blank" rel="noopener noreferrer" className="text-zinc-300 hover:text-amber-300 hover:underline">
        JSON
      </a>
    </div>
  );
}

const LEVEL_STYLE: Record<string, string> = { error: "text-red-300", warn: "text-amber-300", info: "text-zinc-300" };

function LogPanel({ lines, active }: { lines: LogLine[]; active: boolean }) {
  const box = useRef<HTMLDivElement>(null);
  const stick = useRef(true);
  useEffect(() => {
    const el = box.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [lines]);
  return (
    <Panel title="Log" right={<span className="text-xs text-zinc-500">{active ? "live" : `${lines.length} lines`}</span>}>
      <div
        ref={box}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
        }}
        className="h-64 overflow-y-auto font-mono text-[11px] leading-relaxed"
        aria-live="polite"
      >
        {lines.length === 0 && <p className="text-zinc-600">{active ? "Waiting for the swarm…" : "No log lines for this run."}</p>}
        {lines.map((l) => (
          <div key={l.id} className="flex gap-2">
            <span className="shrink-0 text-zinc-600">{new Date(l.time).toLocaleTimeString()}</span>
            <span className={LEVEL_STYLE[l.level] ?? "text-zinc-300"}>{l.msg}</span>
          </div>
        ))}
      </div>
    </Panel>
  );
}

