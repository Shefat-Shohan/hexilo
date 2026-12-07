// Types and calls for the engine API (see api/server.go and api/live.go).

export type RunState = "queued" | "mapping" | "scanning" | "verifying" | "healing" | "completed" | "failed";
export type CellState =
  | "pending"
  | "scanning"
  | "suspected"
  | "clean"
  | "issue"
  | "error"
  | "bandaged"
  | "fix_ready"
  | "healed";
export type Severity = "info" | "low" | "medium" | "high" | "critical";

export type Status = { status: string; version: string; database: string; uptime: string };

export type Mission = {
  name: string;
  description: string;
  source: string;
  cell: string;
  cells: number;
  url?: string;
  skills: string[];
  bees: number;
  budget_usd: number;
  verify_mode: string;
};

export type Run = {
  id: number;
  mission: string;
  state: RunState;
  budget_usd: number;
  cost_usd: number;
  budget_exhausted: boolean;
  error?: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
};

export type Summary = {
  cells: Record<string, number>;
  findings: Record<string, number>;
  skill_runs: number;
  skill_errors: number;
  llm_calls: number;
  llm_cost_usd: number;
  fixes?: Record<string, number>;
};

export type Cell = {
  id: number;
  key: string;
  state: CellState;
  demand: number;
  bee: string | null;
  suspected: number;
  confirmed: number;
  rejected: number;
  merged: number;
  error?: string | null;
};

export type LogLine = { id: number; time: string; level: string; msg: string };
export type Snapshot = { run: Run; summary: Summary; cells: Cell[]; log: LogLine[] | null };

export type Finding = {
  id: number;
  cell_id: number;
  cell_key: string;
  skill: string;
  severity: Severity;
  title: string;
  evidence: string[];
  suggested_fix: string;
  confidence: number;
  state: "suspected" | "confirmed" | "rejected" | "merged";
  merged_into?: number;
  verdict_reason?: string;
  verified_by?: string;
};

export type FixState = "proposed" | "approved" | "applied" | "healed" | "failed" | "declined" | "lifted";

export type Proof = {
  skill: string;
  target: string;
  checked_at: string;
  passed: boolean;
  still_found?: string[];
  evidence?: string[];
  other?: string[];
};

// A prepared bandage or fix for one confirmed finding (see engine/heal).
export type Fix = {
  id: number;
  run_id: number;
  cell_id: number;
  cell_key: string;
  finding_id: number;
  kind: "bandage" | "fix";
  action: string;
  apply: "auto" | "manual"; // manual: a person makes the change on their system
  policy: "automatic" | "ask_me";
  state: FixState;
  summary: string;
  before: string;
  after: string;
  prepared_by: string;
  decided_by?: string;
  proof?: Proof;
  error?: string;
  created_at: string;
  decided_at?: string;
  applied_at?: string;
  checked_at?: string;
};

export type FixRef = { id: number; action: string; apply: string; state: FixState; summary: string };

export type FixItem = {
  rank: number;
  skill: string;
  severity: Severity;
  title: string;
  suggested_fix: string;
  cell_count: number;
  healed: number;
  demand: number;
  occurrences: { cell: string; finding_id: number; title: string; evidence: string[]; fix?: FixRef }[];
};

export type Healing = {
  healed: number;
  waiting: number;
  in_progress: number;
  failed: number;
  declined: number;
  cells_healed: number;
  bandaged: number;
};

export type Report = {
  run_id: number;
  target?: string;
  summary: {
    cells: number;
    cells_with_issues: number;
    confirmed: number;
    rejected: number;
    merged: number;
    fixes: number;
    healing?: Healing;
  };
  fix_list: FixItem[];
};

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message);
  }
}

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, init);
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new ApiError(res.status, (body as { error?: string }).error ?? `HTTP ${res.status}`);
  return body as T;
}

export const api = {
  status: () => call<Status>("/api/status"),
  missions: () => call<Mission[]>("/api/missions"),
  runs: () => call<Run[]>("/api/runs"),
  startRun: (req: { mission: string; url?: string; budget_usd?: number }) =>
    call<{ id: number }>("/api/runs", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(req),
    }),
  cellFindings: (runId: number, cellId: number) => call<Finding[]>(`/api/runs/${runId}/findings?cell=${cellId}`),
  report: (runId: number) => call<Report>(`/api/runs/${runId}/report`),
  fixes: (runId: number, cellId?: number) => call<Fix[]>(`/api/runs/${runId}/fixes${cellId ? `?cell=${cellId}` : ""}`),
  approveFix: (id: number, after?: string) =>
    call<Fix>(`/api/fixes/${id}/approve`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify(after === undefined ? {} : { after }),
    }),
  declineFix: (id: number) => call<Fix>(`/api/fixes/${id}/decline`, { method: "POST" }),
  recheckFix: (id: number) => call<Fix>(`/api/fixes/${id}/recheck`, { method: "POST" }),
  approveAll: (runId: number) => call<{ approved: number }>(`/api/runs/${runId}/fixes/approve-all`, { method: "POST" }),
  reportHTML: (runId: number, download = false) => `/api/runs/${runId}/report.html${download ? "?download=1" : ""}`,
};

export const SEVERITY_RANK: Record<Severity, number> = { info: 0, low: 1, medium: 2, high: 3, critical: 4 };
