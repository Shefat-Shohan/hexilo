import { useState } from "react";
import { api, type Fix, type FixState } from "./api";

// One bandage or fix, with what a person can do about it.

const FIX_STATE: Record<FixState, { label: string; style: string }> = {
  proposed: { label: "Fix ready · needs your approval", style: "bg-indigo-500/15 text-indigo-200" },
  approved: { label: "Approved · applying", style: "bg-sky-500/15 text-sky-200" },
  applied: { label: "Applied · re-checking", style: "bg-sky-500/15 text-sky-200" },
  healed: { label: "Healed", style: "bg-teal-500/15 text-teal-200" },
  failed: { label: "Not healed", style: "bg-red-500/15 text-red-200" },
  declined: { label: "Declined", style: "bg-zinc-700/40 text-zinc-300" },
  lifted: { label: "Lifted", style: "bg-zinc-700/40 text-zinc-300" },
};

export function FixStateBadge({ state, kind }: { state: FixState; kind: Fix["kind"] }) {
  const s = FIX_STATE[state];
  const label = kind === "bandage" ? (state === "applied" ? "Bandage on" : state === "proposed" ? "Bandage · needs your approval" : `Bandage ${s.label.toLowerCase()}`) : s.label;
  return <span className={`rounded-full px-2 py-0.5 text-[11px] font-medium ${s.style}`}>{label}</span>;
}

export default function FixBlock({ fix, onChanged }: { fix: Fix; onChanged: () => void }) {
  const needsText = fix.state === "proposed" && fix.kind === "fix" && fix.apply === "auto" && fix.after.trim() === "";
  const [editing, setEditing] = useState(needsText);
  const [draft, setDraft] = useState(fix.after);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const act = async (f: () => Promise<unknown>) => {
    setBusy(true);
    setErr(null);
    try {
      await f();
      setEditing(false);
      onChanged();
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  const manual = fix.apply === "manual";
  const by = fix.prepared_by === "rules" ? "rules" : fix.prepared_by.replace(/^bee:/, "model ");
  // A bandage is done once applied; a fix waits for its re-check.
  const working = fix.state === "approved" || (fix.state === "applied" && fix.kind === "fix");

  return (
    <div className="mt-2.5 rounded-md border border-zinc-800 bg-zinc-900/70 p-2.5">
      <div className="flex flex-wrap items-center gap-2">
        <FixStateBadge state={fix.state} kind={fix.kind} />
        <span className="text-xs font-medium text-zinc-200">{fix.action}</span>
        <span className="ml-auto text-[11px] text-zinc-500">
          {fix.decided_by === "policy"
            ? "applied by policy"
            : fix.decided_by === "person"
              ? fix.state === "declined"
                ? "declined by you"
                : "approved by you"
              : manual
                ? "you apply it"
                : "approval needed"}{" "}
          · prepared by {by}
        </span>
      </div>
      <p className="mt-1.5 text-xs leading-relaxed text-zinc-300">{fix.summary}</p>

      {fix.kind === "fix" && !editing && fix.after !== "" && (manual ? <Snippet text={fix.after} /> : <Diff before={fix.before} after={fix.after} />)}

      {editing && (
        <div className="mt-2">
          <label className="text-[11px] text-zinc-500">{needsText ? "Write the text for this section" : "Edit the change before approving"}</label>
          <textarea
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            rows={Math.min(10, Math.max(3, draft.split("\n").length + 1))}
            className="mt-1 w-full rounded-md border border-zinc-700 bg-zinc-950 p-2 font-mono text-xs text-zinc-100"
          />
        </div>
      )}

      {fix.error && fix.state !== "healed" && <p className="mt-2 rounded bg-red-950/40 px-2 py-1 text-xs text-red-200">{fix.error}</p>}
      {fix.proof && <ProofLine fix={fix} />}
      {working && <p className="mt-2 animate-pulse text-xs text-sky-300">{fix.apply === "manual" ? "A bee is loading the page again…" : "Applying, then a bee re-checks the cell…"}</p>}

      {(fix.state === "proposed" || fix.state === "failed") && (
        <div className="mt-2.5 flex flex-wrap items-center gap-2">
          {fix.state === "proposed" && (
            <>
              <button
                disabled={busy || (editing && draft.trim() === "" && !manual)}
                onClick={() => act(() => api.approveFix(fix.id, editing ? draft : undefined))}
                className="rounded-md bg-teal-400 px-3 py-1 text-xs font-medium text-zinc-950 hover:bg-teal-300 disabled:opacity-50"
              >
                {manual ? "I applied it · re-check" : editing ? "Approve with this text" : fix.kind === "bandage" ? "Approve bandage" : "Approve fix"}
              </button>
              {!manual && fix.kind === "fix" && !needsText && (
                <button
                  disabled={busy}
                  onClick={() => {
                    setDraft(fix.after);
                    setEditing((v) => !v);
                  }}
                  className="rounded-md border border-zinc-700 px-3 py-1 text-xs text-zinc-200 hover:bg-zinc-800"
                >
                  {editing ? "Cancel edit" : "Edit"}
                </button>
              )}
              <button
                disabled={busy}
                onClick={() => act(() => api.declineFix(fix.id))}
                className="rounded-md px-2 py-1 text-xs text-zinc-400 hover:text-zinc-200"
              >
                Decline
              </button>
            </>
          )}
          {fix.state === "failed" && (
            <button
              disabled={busy}
              onClick={() => act(() => api.recheckFix(fix.id))}
              className="rounded-md border border-zinc-700 px-3 py-1 text-xs text-zinc-200 hover:bg-zinc-800 disabled:opacity-50"
            >
              {manual ? "I changed it again · re-check" : "Re-check again"}
            </button>
          )}
        </div>
      )}
      {err && <p className="mt-2 text-xs text-red-300">{err}</p>}
    </div>
  );
}

function ProofLine({ fix }: { fix: Fix }) {
  const p = fix.proof!;
  const when = new Date(p.checked_at).toLocaleString();
  return (
    <div className={`mt-2 rounded px-2 py-1.5 text-xs ${p.passed ? "bg-teal-950/40 text-teal-100" : "bg-zinc-950 text-zinc-300"}`}>
      <span className="font-medium">{p.passed ? "Proof: " : "Re-check: "}</span>
      {p.skill} ran again on {p.target} at {when}
      {p.passed ? " and no longer finds the problem." : ` and still finds: ${(p.still_found ?? []).join("; ")}.`}
      {p.evidence && p.evidence.length > 0 && !p.passed && (
        <ul className="mt-1 space-y-0.5">
          {p.evidence.slice(0, 4).map((e, i) => (
            <li key={i} className="break-words font-mono text-[11px] text-zinc-400">
              {e}
            </li>
          ))}
        </ul>
      )}
      {p.other && p.other.length > 0 && <div className="mt-1 text-[11px] text-zinc-500">Also reported now: {p.other.join("; ")}</div>}
    </div>
  );
}

function Snippet({ text }: { text: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="relative mt-2">
      <pre className="overflow-x-auto whitespace-pre-wrap break-all rounded bg-zinc-950 p-2 pr-14 font-mono text-[11px] text-zinc-200">{text}</pre>
      <button
        onClick={() => {
          navigator.clipboard?.writeText(text).then(() => {
            setCopied(true);
            setTimeout(() => setCopied(false), 1500);
          });
        }}
        className="absolute right-1.5 top-1.5 rounded bg-zinc-800 px-1.5 py-0.5 text-[11px] text-zinc-300 hover:bg-zinc-700"
      >
        {copied ? "Copied" : "Copy"}
      </button>
    </div>
  );
}

// Word-level diff: removed words struck through in red, added ones in green.
function Diff({ before, after }: { before: string; after: string }) {
  const parts = diffWords(before, after);
  return (
    <div className="mt-2 whitespace-pre-wrap break-words rounded bg-zinc-950 p-2 font-mono text-[11px] leading-relaxed text-zinc-300">
      {parts.map((p, i) =>
        p.op === "=" ? (
          <span key={i}>{p.text}</span>
        ) : p.op === "-" ? (
          <del key={i} className="bg-red-500/20 text-red-200">
            {p.text}
          </del>
        ) : (
          <ins key={i} className="bg-teal-500/20 text-teal-100 no-underline">
            {p.text}
          </ins>
        ),
      )}
    </div>
  );
}

type Part = { op: "=" | "-" | "+"; text: string };

// LCS over words and whitespace; texts here are short (a cell, not a page).
export function diffWords(a: string, b: string): Part[] {
  const A = a.match(/\s+|[^\s]+/g) ?? [];
  const B = b.match(/\s+|[^\s]+/g) ?? [];
  if (A.length * B.length > 4_000_000) return [{ op: "-", text: a }, { op: "+", text: b }];
  const n = A.length, m = B.length;
  const dp: Uint32Array[] = Array.from({ length: n + 1 }, () => new Uint32Array(m + 1));
  for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) dp[i][j] = A[i] === B[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
  const out: Part[] = [];
  const push = (op: Part["op"], text: string) => {
    const last = out[out.length - 1];
    if (last && last.op === op) last.text += text;
    else out.push({ op, text });
  };
  let i = 0, j = 0;
  while (i < n && j < m) {
    if (A[i] === B[j]) (push("=", A[i]), i++, j++);
    else if (dp[i + 1][j] >= dp[i][j + 1]) push("-", A[i++]);
    else push("+", B[j++]);
  }
  while (i < n) push("-", A[i++]);
  while (j < m) push("+", B[j++]);
  return out;
}
