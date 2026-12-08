import { useState, type ReactNode } from "react";
import type { FixPack } from "./api";

// A website fix pack: markup to paste, files to download, server rules,
// a message for the host, and the steps.

function size(n: number) {
  return n >= 1 << 20 ? `${(n / (1 << 20)).toFixed(1)} MB` : `${Math.max(1, Math.round(n / 1024))} KB`;
}

function CopyBox({ text, label }: { text: string; label?: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="relative mt-1">
      {label && <div className="text-[11px] text-zinc-500">{label}</div>}
      <pre className="overflow-x-auto whitespace-pre-wrap break-all rounded bg-zinc-950 p-2 pr-14 font-mono text-[11px] text-zinc-200">{text}</pre>
      <button
        onClick={() => {
          navigator.clipboard?.writeText(text).then(() => {
            setCopied(true);
            setTimeout(() => setCopied(false), 1500);
          });
        }}
        className={`absolute right-1.5 ${label ? "top-5" : "top-1.5"} rounded bg-zinc-800 px-1.5 py-0.5 text-[11px] text-zinc-300 hover:bg-zinc-700`}
      >
        {copied ? "Copied" : "Copy"}
      </button>
    </div>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="mt-2.5">
      <div className="text-[11px] font-semibold uppercase tracking-wide text-zinc-400">{title}</div>
      {children}
    </div>
  );
}

export default function PackView({ pack, fixId }: { pack: FixPack; fixId: number }) {
  const servers = Array.from(new Set((pack.server ?? []).map((r) => r.server)));
  const [server, setServer] = useState(servers[0] ?? "apache");
  return (
    <div className="mt-1">
      {pack.html && pack.html.length > 0 && (
        <Section title="Paste into your page">
          {pack.html.map((s, i) => (
            <div key={i} className="mt-1.5">
              <div className="text-[11px] text-zinc-400">{s.label}</div>
              {s.replace !== undefined && s.replace !== "" && (
                <pre className="mt-1 overflow-x-auto whitespace-pre-wrap break-all rounded bg-red-950/30 p-2 font-mono text-[11px] text-red-200">
                  <span className="text-zinc-500">find: </span>
                  {s.replace}
                </pre>
              )}
              {s.code === "" ? (
                <p className="mt-1 text-[11px] text-zinc-400">…and delete it.</p>
              ) : (
                <CopyBox text={s.code} label={s.replace ? "replace with:" : undefined} />
              )}
            </div>
          ))}
        </Section>
      )}

      {pack.files && pack.files.length > 0 && (
        <Section title="Download">
          <ul className="mt-1 space-y-1">
            {pack.files.map((f) => (
              <li key={f.name} className="flex flex-wrap items-center gap-2 text-xs">
                <a
                  href={`/api/fixes/${fixId}/files/${encodeURIComponent(f.name)}`}
                  className="rounded bg-zinc-800 px-2 py-0.5 font-mono text-[11px] text-teal-200 hover:bg-zinc-700"
                  download
                >
                  {f.name}
                </a>
                <span className="text-zinc-400">
                  {size(f.bytes)}
                  {f.original_bytes ? ` (was ${size(f.original_bytes)}, ${Math.round((1 - f.bytes / f.original_bytes) * 100)}% smaller)` : ""}
                </span>
              </li>
            ))}
          </ul>
        </Section>
      )}

      {pack.server && pack.server.length > 0 && (
        <Section title="Server rules">
          <div className="mt-1 flex gap-1">
            {servers.map((s) => (
              <button
                key={s}
                onClick={() => setServer(s)}
                className={`rounded px-2 py-0.5 text-[11px] ${server === s ? "bg-zinc-700 text-zinc-100" : "bg-zinc-900 text-zinc-400 hover:bg-zinc-800"}`}
              >
                {s === "apache" ? "Apache" : "Nginx"}
              </button>
            ))}
          </div>
          {pack.server
            .filter((r) => r.server === server)
            .map((r, i) => (
              <CopyBox key={i} label={r.label} text={r.code} />
            ))}
        </Section>
      )}

      {pack.host_message && (
        <Section title="Message to your host">
          <CopyBox label={`Subject: ${pack.host_message.subject}`} text={pack.host_message.body} />
        </Section>
      )}

      {pack.steps.length > 0 && (
        <Section title="Steps">
          <ol className="mt-1 list-decimal space-y-0.5 pl-4 text-xs text-zinc-300">
            {pack.steps.map((s, i) => (
              <li key={i}>{s}</li>
            ))}
          </ol>
        </Section>
      )}
    </div>
  );
}
