import { useEffect, useState } from "react";
import { api, type Mission, type Run, type Status } from "./api";
import { ago, duration, usd } from "./format";
import { Panel, RunStateBadge } from "./ui";

// Home: engine status, start a run, run history.
export default function RunsPage({ navigate }: { navigate: (hash: string) => void }) {
  const [status, setStatus] = useState<Status | null>(null);
  const [runs, setRuns] = useState<Run[] | null>(null);
  const [missions, setMissions] = useState<Mission[]>([]);
  const [err, setErr] = useState<string | null>(null);

  useEffect(() => {
    let cancelled = false;
    const load = async () => {
      try {
        const [s, r] = await Promise.all([api.status(), api.runs()]);
        if (cancelled) return;
        setStatus(s);
        setRuns(r);
        setErr(null);
      } catch {
        if (!cancelled) setErr("Engine unreachable");
      }
    };
    load();
    api.missions().then((m) => !cancelled && setMissions(m)).catch(() => {});
    const id = setInterval(load, 4000);
    return () => {
      cancelled = true;
      clearInterval(id);
    };
  }, []);

  const ok = status?.status === "ok" && !err;
  return (
    <div className="flex flex-col gap-6">
      <header className="flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-3xl font-semibold tracking-tight">Swarm</h1>
          <p className="mt-1 text-zinc-400">One queen, many bees. Start a run and watch the hive.</p>
        </div>
        <div className="flex items-center gap-2 text-xs text-zinc-400">
          <span className={`h-2 w-2 rounded-full ${ok ? "bg-emerald-400" : "bg-amber-400"}`} />
          {err ?? (status ? `engine ${status.version} · database ${status.database} · up ${status.uptime}` : "checking…")}
        </div>
      </header>

      <StartRun missions={missions} onStarted={(id) => navigate(`#/runs/${id}`)} />

      <Panel title="Runs">
        {!runs && !err && <p className="text-sm text-zinc-500">Loading…</p>}
        {runs && runs.length === 0 && <p className="text-sm text-zinc-500">No runs yet.</p>}
        {runs && runs.length > 0 && (
          <div className="-mx-4 -my-4 overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="text-left text-xs text-zinc-500">
                <tr className="border-b border-zinc-800">
                  <th className="px-4 py-2 font-normal">Run</th>
                  <th className="px-4 py-2 font-normal">Mission</th>
                  <th className="px-4 py-2 font-normal">State</th>
                  <th className="px-4 py-2 font-normal">Started</th>
                  <th className="px-4 py-2 font-normal">Took</th>
                  <th className="px-4 py-2 text-right font-normal">LLM cost</th>
                </tr>
              </thead>
              <tbody>
                {runs.map((r) => (
                  <tr
                    key={r.id}
                    onClick={() => navigate(`#/runs/${r.id}`)}
                    className="cursor-pointer border-b border-zinc-800/60 last:border-0 hover:bg-zinc-800/40"
                  >
                    <td className="px-4 py-2">
                      <a href={`#/runs/${r.id}`} className="font-mono text-zinc-200" onClick={(e) => e.stopPropagation()}>
                        #{r.id}
                      </a>
                    </td>
                    <td className="px-4 py-2 text-zinc-300">{r.mission}</td>
                    <td className="px-4 py-2">
                      <RunStateBadge state={r.state} />
                    </td>
                    <td className="px-4 py-2 text-zinc-400">{ago(r.created_at)}</td>
                    <td className="px-4 py-2 text-zinc-400">{r.started_at ? duration(r.started_at, r.finished_at) : "–"}</td>
                    <td className="px-4 py-2 text-right tabular-nums text-zinc-400">{usd(r.cost_usd)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </Panel>
    </div>
  );
}

function StartRun({ missions, onStarted }: { missions: Mission[]; onStarted: (id: number) => void }) {
  const [name, setName] = useState("");
  const [url, setUrl] = useState("");
  const [repo, setRepo] = useState("");
  const [budget, setBudget] = useState("");
  const [file, setFile] = useState<File | null>(null);
  const [instructions, setInstructions] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState<string | null>(null);

  const mission = missions.find((m) => m.name === name) ?? missions[0];
  useEffect(() => {
    if (!name && missions.length) setName(missions[0].name);
  }, [missions, name]);
  useEffect(() => {
    setUrl(mission?.url ?? "");
    setRepo(mission?.repo ?? "");
    setBudget(mission ? String(mission.budget_usd) : "");
    setErr(null);
  }, [mission?.name]); // eslint-disable-line react-hooks/exhaustive-deps

  const website = mission?.source === "website";
  const isRepo = mission?.source === "repo";
  const isImage = mission?.source === "image";
  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!mission) return;
    setBusy(true);
    setErr(null);
    try {
      const b = budget.trim() === "" ? undefined : Number(budget);
      if (b !== undefined && (Number.isNaN(b) || b < 0)) throw new Error("Budget must be a number, 0 or more");
      let image_base64: string | undefined;
      if (isImage && file) {
        if (file.size > 12 * 1024 * 1024) throw new Error("The design must be 12 MB or less");
        image_base64 = await readDataURL(file);
      }
      const { id } = await api.startRun({
        mission: mission.name,
        url: website ? url.trim() || undefined : undefined,
        repo: isRepo ? repo.trim() || undefined : undefined,
        budget_usd: b,
        image_base64,
        instructions: isImage ? instructions.trim() || undefined : undefined,
      });
      onStarted(id);
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Panel title="Start a run">
      <form onSubmit={submit} className="grid gap-3 md:grid-cols-[minmax(0,14rem)_minmax(0,1fr)_8rem_auto] md:items-end">
        <label className="flex flex-col gap-1 text-xs text-zinc-400">
          Mission
          <select
            value={mission?.name ?? ""}
            onChange={(e) => setName(e.target.value)}
            className="rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-sm text-zinc-100"
          >
            {missions.map((m) => (
              <option key={m.name} value={m.name}>
                {m.name}
              </option>
            ))}
          </select>
        </label>
        {website ? (
          <label className="flex flex-col gap-1 text-xs text-zinc-400">
            Site URL (its host must be in SWARM_ALLOWED_HOSTS)
            <input
              type="url"
              required
              value={url}
              onChange={(e) => setUrl(e.target.value)}
              placeholder="https://your-site.example/"
              className="rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-sm text-zinc-100 placeholder:text-zinc-600"
            />
          </label>
        ) : isRepo ? (
          <label className="flex flex-col gap-1 text-xs text-zinc-400">
            Repository (a git folder inside SWARM_REPO_ROOTS)
            <input
              required
              value={repo}
              onChange={(e) => setRepo(e.target.value)}
              placeholder="vulnerable-api"
              className="rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-2 font-mono text-sm text-zinc-100 placeholder:text-zinc-600"
            />
          </label>
        ) : isImage ? (
          <label className="flex flex-col gap-1 text-xs text-zinc-400">
            Design image (PNG or JPEG, 320–2400 px wide){mission?.image && !file ? ` · default: ${mission.image}` : ""}
            <input
              type="file"
              accept="image/png,image/jpeg"
              onChange={(e) => setFile(e.target.files?.[0] ?? null)}
              className="rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-1.5 text-sm text-zinc-300 file:mr-3 file:rounded file:border-0 file:bg-zinc-800 file:px-2 file:py-1 file:text-zinc-200"
            />
          </label>
        ) : (
          <div className="text-xs text-zinc-500 md:pb-2.5">
            {mission ? `${mission.cells} ${mission.cell} cells · skills: ${mission.skills.join(", ")}` : "No missions loaded"}
          </div>
        )}
        <label className="flex flex-col gap-1 text-xs text-zinc-400">
          LLM budget ($, 0 = no cap)
          <input
            inputMode="decimal"
            value={budget}
            onChange={(e) => setBudget(e.target.value)}
            className="rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-sm tabular-nums text-zinc-100"
          />
        </label>
        <button
          type="submit"
          disabled={busy || !mission}
          className="rounded-md bg-amber-400 px-4 py-2 text-sm font-medium text-zinc-950 hover:bg-amber-300 disabled:opacity-50"
        >
          {busy ? "Starting…" : "Start run"}
        </button>
      </form>
      {mission?.description && <p className="mt-2 text-xs text-zinc-500">{mission.description}</p>}
      {isImage && (
        <label className="mt-3 flex flex-col gap-1 text-xs text-zinc-400">
          What the page is for (optional)
          <textarea
            value={instructions}
            onChange={(e) => setInstructions(e.target.value)}
            maxLength={1000}
            rows={2}
            placeholder="A landing page for a coffee shop in Dhaka; keep it simple."
            className="rounded-md border border-zinc-700 bg-zinc-950 px-2.5 py-2 text-sm text-zinc-100 placeholder:text-zinc-600"
          />
          <span className="text-zinc-500">
            The queen reads the design into sections; builder bees write each one, and every section is rendered and compared with the design
            (target {Math.round((mission?.match_target ?? 0.9) * 100)}%, up to {mission?.max_rounds ?? 3} rounds). The finished page gets a health
            check and can be downloaded as a zip.
          </span>
        </label>
      )}
      {isRepo && (
        <p className="mt-1 text-xs text-zinc-500">
          Skills: {mission.skills.join(", ")}.{" "}
          {mission.test ? (
            <>
              Code fixes are proven with <code className="text-zinc-300">{mission.test}</code> in a sandbox (no network) and land on new branches; your
              checked-out branch is never touched.
            </>
          ) : (
            "The mission has no test command, so code fixes are offered as suggestions."
          )}
        </p>
      )}
      {err && <p className="mt-2 text-sm text-red-300">{err}</p>}
    </Panel>
  );
}

function readDataURL(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const r = new FileReader();
    r.onload = () => resolve(String(r.result));
    r.onerror = () => reject(new Error("Could not read the image"));
    r.readAsDataURL(file);
  });
}
