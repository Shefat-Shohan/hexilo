import { useEffect, useState } from "react";
import { api, type Cell, type CellDetail, type RunState } from "./api";
import { Panel } from "./ui";

// Image-to-website runs: the design next to what the swarm built.
export function isImageRun(cells: Cell[]) {
  return cells.some((c) => c.round !== undefined && c.round !== null);
}

const pct = (n: number | undefined) => (n === undefined ? "–" : `${Math.round(n * 100)}%`);

export function scoreTone(score: number | undefined, target = 0.9) {
  if (score === undefined) return "text-zinc-500";
  if (score >= target) return "text-emerald-300";
  if (score >= target - 0.15) return "text-amber-300";
  return "text-red-300";
}

export default function SitePanel({ runId, state, cells, onSelect }: { runId: number; state: RunState; cells: Cell[]; onSelect: (id: number) => void }) {
  const [view, setView] = useState<"side" | "page">("side");
  const sections = cells.filter((c) => c.round !== undefined && c.round !== null);
  const page = cells.find((c) => c.key === "index.html");
  // The render changes each round; its URL carries a version so it reloads.
  const shotVersion = sections.map((c) => `${c.score ?? ""}`).join(",") + (page?.state ?? "");
  const hasShot = sections.some((c) => c.score !== undefined);
  const built = !!page;
  const scored = sections.filter((c) => c.score !== undefined);
  const matched = scored.filter((c) => c.state === "clean").length;

  return (
    <Panel
      title="Design and build"
      right={
        <div className="flex items-center gap-3 text-xs">
          <div className="flex overflow-hidden rounded-md border border-zinc-700">
            <button onClick={() => setView("side")} className={`px-2.5 py-1 ${view === "side" ? "bg-zinc-800 text-zinc-100" : "text-zinc-400"}`}>
              Side by side
            </button>
            <button
              onClick={() => setView("page")}
              disabled={!built}
              className={`px-2.5 py-1 disabled:opacity-40 ${view === "page" ? "bg-zinc-800 text-zinc-100" : "text-zinc-400"}`}
            >
              Live page
            </button>
          </div>
          {built && (
            <>
              <a href={api.sitePage(runId)} target="_blank" rel="noopener noreferrer" className="text-zinc-300 hover:text-amber-300 hover:underline">
                Open
              </a>
              <a href={api.siteZip(runId)} className="text-zinc-300 hover:text-amber-300 hover:underline">
                Download zip
              </a>
            </>
          )}
        </div>
      }
    >
      {sections.length > 0 && (
        <div className="mb-3 flex flex-wrap gap-1.5">
          {sections.map((c) => (
            <button
              key={c.id}
              onClick={() => onSelect(c.id)}
              className="rounded-md border border-zinc-800 bg-zinc-950/60 px-2 py-1 text-left text-xs hover:border-zinc-600"
              title={`round ${(c.round ?? 0) + 1}`}
            >
              <span className="font-mono text-zinc-300">{c.key}</span>{" "}
              <span className={`tabular-nums ${scoreTone(c.score)}`}>{c.state === "scanning" ? "building…" : pct(c.score)}</span>
            </button>
          ))}
          {scored.length > 0 && (
            <span className="self-center px-1 text-xs text-zinc-500">
              {matched} of {sections.length} sections match
            </span>
          )}
        </div>
      )}
      {view === "side" ? (
        <div className="grid grid-cols-2 gap-3">
          <figure>
            <figcaption className="mb-1 text-[11px] uppercase tracking-wide text-zinc-500">Design</figcaption>
            <div className="max-h-[640px] overflow-y-auto rounded-md border border-zinc-800 bg-white">
              <img src={api.designFile(runId, "source.png")} alt="The design image" className="w-full" />
            </div>
          </figure>
          <figure>
            <figcaption className="mb-1 text-[11px] uppercase tracking-wide text-zinc-500">
              Built {state === "scanning" ? "(latest render)" : ""}
            </figcaption>
            <div className="max-h-[640px] overflow-y-auto rounded-md border border-zinc-800 bg-white">
              {hasShot ? (
                <img src={api.designFile(runId, "shot.png", shotVersion)} alt="The built page, rendered" className="w-full" />
              ) : (
                <p className="p-6 text-sm text-zinc-500">The bees are building the first round…</p>
              )}
            </div>
          </figure>
        </div>
      ) : (
        <iframe
          title="The built page"
          src={api.sitePage(runId)}
          sandbox=""
          className="h-[640px] w-full rounded-md border border-zinc-800 bg-white"
        />
      )}
    </Panel>
  );
}

type History = { round: number; score: number }[];

// SectionDetail shows one section: its design crop, how it rendered, the
// score per round and the diff bee's notes.
export function SectionDetail({ runId, cellId, version }: { runId: number; cellId: number; version: string }) {
  const [cell, setCell] = useState<CellDetail | null>(null);
  useEffect(() => {
    let cancelled = false;
    api
      .cellDetails(runId)
      .then((cs) => !cancelled && setCell(cs.find((c) => c.id === cellId) ?? null))
      .catch(() => {});
    return () => {
      cancelled = true;
    };
  }, [runId, cellId, version]);
  if (!cell || cell.type !== "section") return null;
  const ctx = cell.context;
  const history = (ctx.history as History | undefined) ?? [];
  const feedback = (ctx.feedback as string[] | undefined) ?? [];
  const target = (ctx.target as number | undefined) ?? 0.9;
  const score = ctx.score as number | undefined;
  const source = String(ctx.source ?? "").split("/").pop() ?? "";
  return (
    <div className="mb-3 space-y-2.5">
      <div className="text-xs text-zinc-400">
        {String(ctx.name ?? "")} · {String(ctx.kind ?? "")} · {String(ctx.width ?? "")}×{String(ctx.height ?? "")} px
      </div>
      <div className="grid grid-cols-2 gap-2">
        <figure>
          <figcaption className="mb-1 text-[10px] uppercase tracking-wide text-zinc-500">Design</figcaption>
          <img src={api.designFile(runId, source)} alt="The section in the design" className="w-full rounded border border-zinc-800 bg-white" />
        </figure>
        <figure>
          <figcaption className="mb-1 text-[10px] uppercase tracking-wide text-zinc-500">Built</figcaption>
          {score !== undefined ? (
            <img
              src={api.designFile(runId, `render_${cell.id}.png`, `${history.length}`)}
              alt="The section as built"
              className="w-full rounded border border-zinc-800 bg-white"
            />
          ) : (
            <div className="rounded border border-zinc-800 p-3 text-xs text-zinc-500">Not rendered yet</div>
          )}
        </figure>
      </div>
      {history.length > 0 && (
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <span className="text-zinc-500">Match by round:</span>
          {history.map((h) => (
            <span key={h.round} className={`tabular-nums ${scoreTone(h.score, target)}`}>
              {h.round}: {pct(h.score)}
            </span>
          ))}
          <span className="text-zinc-500">target {pct(target)}</span>
        </div>
      )}
      {feedback.length > 0 && cell.state !== "clean" && (
        <div className="rounded-md border border-zinc-800 bg-zinc-950/60 p-2.5">
          <div className="mb-1 text-[11px] uppercase tracking-wide text-zinc-500">What the diff bee saw</div>
          <ul className="list-disc space-y-0.5 pl-4 text-xs text-zinc-300">
            {feedback.map((f, i) => (
              <li key={i}>{f}</li>
            ))}
          </ul>
        </div>
      )}
      {typeof ctx.builder_notes === "string" && ctx.builder_notes && (
        <p className="text-xs text-zinc-400">
          <span className="text-zinc-500">Builder: </span>
          {ctx.builder_notes}
        </p>
      )}
    </div>
  );
}
