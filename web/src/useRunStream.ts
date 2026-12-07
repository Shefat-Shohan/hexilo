import { useEffect, useReducer } from "react";
import type { Cell, CellState, LogLine, Run, RunState, Snapshot, Summary } from "./api";

// Live state of one run, fed by GET /api/runs/{id}/events (Server-Sent Events).
// The stream starts with a snapshot; later events are small patches. An event
// can arrive slightly out of order with the snapshot, so states only move
// forward (a cell never goes from "issue" back to "scanning").

export type { LogLine };

export type Live = {
  run: Run | null;
  summary: Summary | null;
  cells: Cell[];
  index: Map<number, number>; // cell id -> position in cells
  changed: Map<number, number>; // cell id -> time it last changed (for the flash)
  log: LogLine[];
  fixTick: number; // bumps on every fix event
  fixCells: Map<number, number>; // cell id -> fix events seen (to reload that cell's fixes)
  brainTick: number; // bumps on every new broadcast version
  chatTick: number; // bumps on every chat message
  connected: boolean;
  error: string | null;
};

// Healing moves a cell between issue, bandaged and fix_ready (same rank, so
// any order is accepted) until it is healed, which is final.
const CELL_RANK: Record<CellState, number> = {
  pending: 0,
  scanning: 1,
  suspected: 2,
  error: 3,
  clean: 3,
  issue: 3,
  bandaged: 3,
  fix_ready: 3,
  healed: 4,
};
const RUN_RANK: Record<RunState, number> = { queued: 0, mapping: 1, scanning: 2, verifying: 3, healing: 4, completed: 5, failed: 5 };
const MAX_LOG = 400;

type Action =
  | { type: "snapshot"; snap: Snapshot }
  | { type: "run"; data: Partial<Run> }
  | { type: "cell"; data: Partial<Cell> & { id: number } }
  | { type: "log"; line: LogLine }
  | { type: "fix"; cellId: number }
  | { type: "broadcast" }
  | { type: "chat" }
  | { type: "connected"; value: boolean }
  | { type: "error"; msg: string };

function reducer(s: Live, a: Action): Live {
  switch (a.type) {
    case "snapshot": {
      const index = new Map(a.snap.cells.map((c, i) => [c.id, i] as const));
      // The snapshot's log is the stored tail; keep any newer live lines.
      const snapLog = a.snap.log ?? [];
      const seen = new Set(snapLog.map((l) => l.id));
      const log = [...snapLog, ...s.log.filter((l) => !seen.has(l.id))].slice(-MAX_LOG);
      return { ...s, run: a.snap.run, summary: a.snap.summary, cells: a.snap.cells, index, log, error: null, connected: true };
    }
    case "run": {
      if (!s.run) return s;
      const next = { ...s.run, ...a.data };
      if (a.data.state && RUN_RANK[a.data.state] < RUN_RANK[s.run.state]) next.state = s.run.state;
      if (a.data.state === "completed" || a.data.state === "failed") next.finished_at ??= new Date().toISOString();
      if (a.data.state === "mapping") next.started_at ??= new Date().toISOString();
      return { ...s, run: next };
    }
    case "cell": {
      const i = s.index.get(a.data.id);
      if (i === undefined) return s;
      const cur = s.cells[i];
      const st = a.data.state;
      // Only a bee handing a cell back may move it backwards.
      // A section sent round again (image runs) carries its round.
      const backwards =
        st && CELL_RANK[st] < CELL_RANK[cur.state] && !(cur.state === "scanning" && st === "pending") && a.data.round === undefined;
      if (backwards) return s;
      const cells = s.cells.slice();
      cells[i] = { ...cur, ...a.data };
      const changed = new Map(s.changed);
      if (st && st !== cur.state) changed.set(cur.id, performance.now());
      return { ...s, cells, changed };
    }
    case "log": {
      // Concurrent bees may commit slightly out of id order, so dedupe by id
      // (a line can come both in a snapshot and as an event).
      if (s.log.some((l) => l.id === a.line.id)) return s;
      return { ...s, log: [...s.log, a.line].slice(-MAX_LOG) };
    }
    case "fix": {
      const fixCells = new Map(s.fixCells);
      fixCells.set(a.cellId, (fixCells.get(a.cellId) ?? 0) + 1);
      return { ...s, fixTick: s.fixTick + 1, fixCells };
    }
    case "broadcast":
      return { ...s, brainTick: s.brainTick + 1 };
    case "chat":
      return { ...s, chatTick: s.chatTick + 1 };
    case "connected":
      return { ...s, connected: a.value };
    case "error":
      return { ...s, error: a.msg, connected: false };
  }
}

const initial: Live = {
  run: null,
  summary: null,
  cells: [],
  index: new Map(),
  changed: new Map(),
  log: [],
  fixTick: 0,
  fixCells: new Map(),
  brainTick: 0,
  chatTick: 0,
  connected: false,
  error: null,
};

export function useRunStream(runId: number): Live {
  const [state, dispatch] = useReducer(reducer, initial);

  useEffect(() => {
    let es: EventSource | null = null;
    let closed = false;

    const open = () => {
      es?.close();
      es = new EventSource(`/api/runs/${runId}/events`);
      es.addEventListener("snapshot", (e) => {
        const snap = JSON.parse((e as MessageEvent).data) as Snapshot;
        // The stream stays open after a run finishes: fixes are approved and
        // re-checked later, and their events arrive here too.
        dispatch({ type: "snapshot", snap });
      });
      es.addEventListener("run", (e) => {
        const ev = JSON.parse((e as MessageEvent).data);
        dispatch({ type: "run", data: ev.data });
        if (ev.data.state === "completed" || ev.data.state === "failed") {
          // Reload once for final counts.
          setTimeout(() => !closed && open(), 300);
        }
      });
      es.addEventListener("cell", (e) => {
        dispatch({ type: "cell", data: JSON.parse((e as MessageEvent).data).data });
      });
      es.addEventListener("cells", () => {
        // New cells (the map finished): reconnect for a fresh snapshot.
        open();
      });
      es.addEventListener("fix", (e) => {
        dispatch({ type: "fix", cellId: JSON.parse((e as MessageEvent).data).data.cell_id });
      });
      es.addEventListener("broadcast", () => dispatch({ type: "broadcast" }));
      es.addEventListener("chat", () => dispatch({ type: "chat" }));
      es.addEventListener("log", (e) => {
        const ev = JSON.parse((e as MessageEvent).data);
        dispatch({ type: "log", line: { id: ev.data.id, time: ev.time, level: ev.data.level, msg: ev.data.msg } });
      });
      es.onopen = () => dispatch({ type: "connected", value: true });
      es.onerror = () => {
        if (closed) return;
        // EventSource retries by itself; a 404 closes it for good.
        if (es?.readyState === EventSource.CLOSED) dispatch({ type: "error", msg: "Run not found or engine unreachable" });
        else dispatch({ type: "connected", value: false });
      };
    };
    open();
    return () => {
      closed = true;
      es?.close();
    };
  }, [runId]);

  return state;
}
