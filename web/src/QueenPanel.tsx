import { useEffect, useRef, useState } from "react";
import { api, type BroadcastChange, type BroadcastFilter, type BroadcastRow, type ChatMessage, type RunState } from "./api";
import { Panel } from "./ui";

// The queen's side of a run: her current broadcast to every bee, how it
// changed, and a chat in which she answers questions (in English or Bangla)
// and may propose a new broadcast that you send to the swarm.

const LIVE: RunState[] = ["queued", "mapping", "scanning", "verifying"];

export default function QueenPanel({
  runId,
  state,
  brainTick,
  chatTick,
  focus,
}: {
  runId: number;
  state: RunState;
  brainTick: number;
  chatTick: number;
  focus?: { id: number; key: string };
}) {
  const [versions, setVersions] = useState<BroadcastRow[] | null>(null);
  const [err, setErr] = useState<string | null>(null);
  const [history, setHistory] = useState(false);
  useEffect(() => {
    api
      .broadcasts(runId)
      .then((v) => (setVersions(v), setErr(null)))
      .catch((e) => setErr(e instanceof Error ? e.message : String(e)));
  }, [runId, brainTick]);

  const current = versions && versions.length ? versions[versions.length - 1] : null;
  return (
    <div className="grid grid-cols-1 gap-5 lg:grid-cols-2">
      <Panel
        title={current ? `Queen's broadcast · v${current.version}` : "Queen's broadcast"}
        right={
          versions && versions.length > 1 ? (
            <button onClick={() => setHistory((h) => !h)} className="text-xs text-zinc-500 hover:text-zinc-300">
              {history ? "Hide history" : `History (${versions.length})`}
            </button>
          ) : undefined
        }
      >
        {err && <p className="text-sm text-red-300">{err}</p>}
        {!err && !current && <p className="text-sm text-zinc-500">The queen writes her broadcast once the hive is mapped.</p>}
        {current && <BroadcastView b={current} />}
        {history && versions && (
          <ol className="mt-4 space-y-2 border-t border-zinc-800 pt-3">
            {versions
              .slice()
              .reverse()
              .map((v) => (
                <li key={v.version} className="text-xs text-zinc-400">
                  <span className="mr-2 font-mono text-amber-300">v{v.version}</span>
                  <span className="text-zinc-500">{authorLabel(v.author)}</span>
                  {v.reason && <span>: {v.reason}</span>}
                  <span className="ml-2 text-zinc-600">{new Date(v.created_at).toLocaleTimeString()}</span>
                </li>
              ))}
          </ol>
        )}
      </Panel>
      <ChatPanel runId={runId} live={LIVE.includes(state)} chatTick={chatTick} focus={focus} />
    </div>
  );
}

function authorLabel(author: string) {
  if (author === "person") return "sent by you";
  if (author === "mission") return "from the mission";
  if (author.startsWith("queen:")) return `the queen (${author.slice(6)})`;
  return author;
}

function BroadcastView({ b }: { b: BroadcastRow }) {
  return (
    <div className="space-y-3 text-sm">
      {b.goal && <p className="text-zinc-200">{b.goal}</p>}
      {b.priorities.length > 0 && (
        <Field label="Priorities">
          <ol className="flex flex-wrap gap-1.5">
            {b.priorities.map((p, i) => (
              <li key={i} className="rounded bg-zinc-800 px-2 py-0.5 text-xs text-zinc-300">
                {i + 1}. {p}
              </li>
            ))}
          </ol>
        </Field>
      )}
      {b.rules.length > 0 && (
        <Field label="Rules">
          <ul className="list-disc space-y-0.5 pl-5 text-xs text-zinc-300">
            {b.rules.map((r, i) => (
              <li key={i}>{r}</li>
            ))}
          </ul>
        </Field>
      )}
      {b.ignore.length > 0 && (
        <Field label="Ignored">
          <ul className="space-y-0.5 text-xs text-zinc-400">
            {b.ignore.map((f, i) => (
              <li key={i}>{describeFilter(f)}</li>
            ))}
          </ul>
        </Field>
      )}
      <div className="flex flex-wrap gap-x-5 gap-y-1 text-xs text-zinc-500">
        <span>
          Reports in <span className="text-zinc-300">{b.language === "bn" ? "Bangla (বাংলা)" : "English"}</span>
        </span>
        <span>
          {b.escalate_below > 0 ? (
            <>
              Rule reports under <span className="text-zinc-300">{Math.round(b.escalate_below * 100)}%</span> confidence go to a stronger brain
            </>
          ) : (
            "No escalation"
          )}
        </span>
      </div>
    </div>
  );
}

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <div>
      <div className="mb-1 text-[11px] uppercase tracking-wide text-zinc-500">{label}</div>
      {children}
    </div>
  );
}

function describeFilter(f: BroadcastFilter) {
  let s = f.skill ? `${f.skill} reports` : "reports";
  if (f.title_contains) s += ` about "${f.title_contains}"`;
  if (f.below_severity) s += ` less severe than ${f.below_severity}`;
  if (f.reason) s += ` (${f.reason})`;
  return s;
}

function describeChange(c: BroadcastChange): string[] {
  const out: string[] = [];
  if (c.goal) out.push(`Goal: ${c.goal}`);
  for (const r of c.add_rules ?? []) out.push(`Add rule: ${r}`);
  for (const r of c.remove_rules ?? []) out.push(`Remove rule: ${r}`);
  if (c.priorities?.length) out.push(`Priorities: ${c.priorities.join(", ")}`);
  if (c.language) out.push(`Reports in ${c.language === "bn" ? "Bangla" : "English"}`);
  if (c.escalate_below !== undefined) out.push(c.escalate_below > 0 ? `Escalate under ${Math.round(c.escalate_below * 100)}% confidence` : "No escalation");
  for (const f of c.add_ignore ?? []) out.push(`Ignore ${describeFilter(f)}`);
  for (const f of c.remove_ignore ?? []) out.push(`Stop ignoring ${describeFilter(f)}`);
  return out;
}

function ChatPanel({ runId, live, chatTick, focus }: { runId: number; live: boolean; chatTick: number; focus?: { id: number; key: string } }) {
  const [msgs, setMsgs] = useState<ChatMessage[]>([]);
  const [text, setText] = useState("");
  const [aboutCell, setAboutCell] = useState(true);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const box = useRef<HTMLDivElement>(null);

  useEffect(() => {
    api
      .chat(runId)
      .then(setMsgs)
      .catch(() => undefined);
  }, [runId, chatTick]);
  useEffect(() => {
    const el = box.current;
    if (el) el.scrollTop = el.scrollHeight;
  }, [msgs.length, busy]);

  const ask = async () => {
    const q = text.trim();
    if (!q || busy) return;
    setBusy(true);
    setErr(null);
    try {
      const { question, answer } = await api.ask(runId, q, aboutCell && focus ? focus.id : undefined);
      setText("");
      setMsgs((m) => merge(m, [question, answer]));
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Panel title="Ask the queen" right={<span className="text-xs text-zinc-500">English or বাংলা</span>}>
      <div ref={box} className="flex max-h-80 min-h-32 flex-col gap-2 overflow-y-auto pr-1">
        {msgs.length === 0 && !busy && (
          <p className="text-sm text-zinc-500">
            Ask what the swarm found, why a cell was flagged, or tell her how the bees should work, e.g. "skip the repeated-word reports" or
            "রিপোর্টগুলো বাংলায় লেখো".
          </p>
        )}
        {msgs.map((m) => (
          <Message key={m.id} runId={runId} m={m} live={live} onSent={(v) => setMsgs((xs) => xs.map((x) => (x.id === m.id ? { ...x, applied_version: v } : x)))} />
        ))}
        {busy && <p className="text-xs text-zinc-500">The queen is thinking…</p>}
      </div>
      {err && <p className="mt-2 text-xs text-red-300">{err}</p>}
      <form
        className="mt-3 flex flex-col gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          void ask();
        }}
      >
        <textarea
          value={text}
          onChange={(e) => setText(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter" && !e.shiftKey) {
              e.preventDefault();
              void ask();
            }
          }}
          rows={2}
          maxLength={2000}
          placeholder="Ask the queen…"
          className="w-full resize-none rounded-md border border-zinc-700 bg-zinc-950 px-3 py-2 text-sm text-zinc-100 placeholder:text-zinc-600 focus:border-amber-400 focus:outline-none"
        />
        <div className="flex items-center gap-3">
          {focus && (
            <label className="flex min-w-0 items-center gap-1.5 text-xs text-zinc-400">
              <input type="checkbox" checked={aboutCell} onChange={(e) => setAboutCell(e.target.checked)} className="accent-amber-400" />
              <span className="truncate">
                about <span className="font-mono text-zinc-300">{focus.key}</span>
              </span>
            </label>
          )}
          <button
            type="submit"
            disabled={busy || !text.trim()}
            className="ml-auto rounded-md bg-amber-400 px-3 py-1 text-xs font-medium text-zinc-950 hover:bg-amber-300 disabled:opacity-50"
          >
            Ask
          </button>
        </div>
      </form>
    </Panel>
  );
}

function merge(a: ChatMessage[], b: ChatMessage[]) {
  const seen = new Set(a.map((m) => m.id));
  return [...a, ...b.filter((m) => !seen.has(m.id))].sort((x, y) => x.id - y.id);
}

function Message({ runId, m, live, onSent }: { runId: number; m: ChatMessage; live: boolean; onSent: (version: number) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);
  const mine = m.role === "person";
  const send = async () => {
    setBusy(true);
    setErr(null);
    try {
      const { version } = await api.rebroadcast(runId, { chat_message_id: m.id });
      onSent(version);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div className={`max-w-[90%] rounded-lg px-3 py-2 text-sm ${mine ? "self-end bg-zinc-800 text-zinc-100" : "self-start border border-amber-400/20 bg-amber-400/5 text-zinc-200"}`}>
      {!mine && <div className="mb-0.5 text-[11px] text-amber-300/80">Queen</div>}
      <p className="whitespace-pre-wrap leading-relaxed">{m.text}</p>
      {m.proposal && (
        <div className="mt-2 rounded-md border border-zinc-700 bg-zinc-950/60 p-2">
          <div className="mb-1 text-[11px] uppercase tracking-wide text-zinc-500">Proposed broadcast change</div>
          <ul className="list-disc space-y-0.5 pl-4 text-xs text-zinc-300">
            {describeChange(m.proposal).map((l, i) => (
              <li key={i}>{l}</li>
            ))}
          </ul>
          {m.proposal.reason && <p className="mt-1 text-xs text-zinc-500">Why: {m.proposal.reason}</p>}
          <div className="mt-2">
            {m.applied_version ? (
              <span className="text-xs text-teal-300">Sent to the swarm as v{m.applied_version}</span>
            ) : live ? (
              <button
                onClick={send}
                disabled={busy}
                className="rounded-md bg-amber-400 px-2.5 py-1 text-xs font-medium text-zinc-950 hover:bg-amber-300 disabled:opacity-50"
              >
                {busy ? "Sending…" : "Send to the swarm"}
              </button>
            ) : (
              <span className="text-xs text-zinc-500">The run is over, so this would change nothing.</span>
            )}
          </div>
          {err && <p className="mt-1 text-xs text-red-300">{err}</p>}
        </div>
      )}
    </div>
  );
}
