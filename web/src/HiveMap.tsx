import { useEffect, useMemo, useRef, useState } from "react";
import type { Cell, CellState } from "./api";
import { beeName, shortKey, STATE_LABEL } from "./format";

// The hive map: one hexagon per cell, in a spiral from the centre. Cells
// come sorted by demand, so the busiest pages sit in the middle.
//
// Drawing is split in two: a static layer (every cell's colour) redrawn only
// when cells change, and an animated layer each frame (working bees, the
// flash when a cell changes, hover and selection).

export const STATE_COLOR: Record<CellState, string> = {
  pending: "#3f3f46",
  scanning: "#f59e0b",
  suspected: "#fb923c",
  clean: "#10b981",
  issue: "#ef4444",
  error: "#a855f7",
  bandaged: "#38bdf8",
  fix_ready: "#6366f1",
  healed: "#2dd4bf",
};

// Cells that still carry confirmed issues show their count; healed cells a check.
const COUNTED = new Set<CellState>(["issue", "bandaged", "fix_ready"]);

const SQRT3 = Math.sqrt(3);
const DIRS: [number, number][] = [
  [1, 0],
  [1, -1],
  [0, -1],
  [-1, 0],
  [-1, 1],
  [0, 1],
];
const FLASH_MS = 900;

/** Axial coordinates of the first n hexes of a spiral around (0,0). */
function spiral(n: number): [number, number][] {
  const out: [number, number][] = n > 0 ? [[0, 0]] : [];
  for (let k = 1; out.length < n; k++) {
    let q = DIRS[4][0] * k;
    let r = DIRS[4][1] * k;
    for (let side = 0; side < 6; side++) {
      for (let step = 0; step < k; step++) {
        if (out.length >= n) return out;
        out.push([q, r]);
        q += DIRS[side][0];
        r += DIRS[side][1];
      }
    }
  }
  return out;
}

type Layout = { size: number; ox: number; oy: number; centers: [number, number][]; height: number };

function layout(n: number, width: number): Layout {
  const coords = spiral(n);
  const unit = coords.map(([q, r]) => [SQRT3 * (q + r / 2), 1.5 * r] as [number, number]);
  let minX = 0, maxX = 0, minY = 0, maxY = 0;
  for (const [x, y] of unit) {
    minX = Math.min(minX, x);
    maxX = Math.max(maxX, x);
    minY = Math.min(minY, y);
    maxY = Math.max(maxY, y);
  }
  const bw = maxX - minX + SQRT3;
  const bh = maxY - minY + 2;
  const pad = 16;
  const size = Math.max(3, Math.min(34, (width - pad * 2) / bw, 520 / bh));
  const height = Math.max(160, bh * size + pad * 2);
  const ox = width / 2 - ((minX + maxX) / 2) * size;
  const oy = height / 2 - ((minY + maxY) / 2) * size;
  return { size, ox, oy, height, centers: unit.map(([x, y]) => [ox + x * size, oy + y * size]) };
}

function hexPath(ctx: CanvasRenderingContext2D, x: number, y: number, s: number) {
  ctx.beginPath();
  for (let i = 0; i < 6; i++) {
    const a = (Math.PI / 180) * (60 * i - 30);
    const px = x + s * Math.cos(a);
    const py = y + s * Math.sin(a);
    if (i === 0) ctx.moveTo(px, py);
    else ctx.lineTo(px, py);
  }
  ctx.closePath();
}

type Props = {
  cells: Cell[];
  changed: Map<number, number>;
  selected: number | null;
  onSelect: (id: number | null) => void;
};

export default function HiveMap({ cells, changed, selected, onSelect }: Props) {
  const wrap = useRef<HTMLDivElement>(null);
  const canvas = useRef<HTMLCanvasElement>(null);
  const [width, setWidth] = useState(800);
  const [hover, setHover] = useState<number | null>(null);
  const [tip, setTip] = useState<{ x: number; y: number } | null>(null);

  useEffect(() => {
    const el = wrap.current;
    if (!el) return;
    const ro = new ResizeObserver(([e]) => setWidth(Math.max(240, Math.floor(e.contentRect.width))));
    ro.observe(el);
    return () => ro.disconnect();
  }, []);

  const lay = useMemo(() => layout(cells.length, width), [cells.length, width]);

  // Static layer: redrawn when cells or the layout change.
  const staticLayer = useMemo(() => {
    const dpr = window.devicePixelRatio || 1;
    const c = document.createElement("canvas");
    c.width = Math.ceil(width * dpr);
    c.height = Math.ceil(lay.height * dpr);
    const ctx = c.getContext("2d")!;
    ctx.scale(dpr, dpr);
    const s = lay.size * 0.92;
    cells.forEach((cell, i) => {
      const [x, y] = lay.centers[i];
      hexPath(ctx, x, y, s);
      ctx.fillStyle = cell.state === "scanning" ? STATE_COLOR.pending : STATE_COLOR[cell.state];
      ctx.fill();
      const label = cell.state === "healed" ? "✓" : COUNTED.has(cell.state) && cell.confirmed > 0 ? String(cell.confirmed) : "";
      if (lay.size >= 18 && label) {
        ctx.fillStyle = cell.state === "healed" ? "rgba(4,47,46,0.9)" : "rgba(255,255,255,0.92)";
        ctx.font = `600 ${Math.round(lay.size * 0.55)}px ui-sans-serif, system-ui`;
        ctx.textAlign = "center";
        ctx.textBaseline = "middle";
        ctx.fillText(label, x, y + 1);
      }
    });
    return c;
  }, [cells, lay, width]);

  // Animated layer.
  const live = useRef({ cells, changed, selected, hover, lay, staticLayer });
  live.current = { cells, changed, selected, hover, lay, staticLayer };

  useEffect(() => {
    const el = canvas.current;
    if (!el) return;
    let raf = 0;
    const draw = (now: number) => {
      const { cells, changed, selected, hover, lay, staticLayer } = live.current;
      const dpr = window.devicePixelRatio || 1;
      const w = Math.ceil(width * dpr);
      const h = Math.ceil(lay.height * dpr);
      if (el.width !== w || el.height !== h) {
        el.width = w;
        el.height = h;
      }
      const ctx = el.getContext("2d")!;
      ctx.setTransform(1, 0, 0, 1, 0, 0);
      ctx.clearRect(0, 0, w, h);
      ctx.drawImage(staticLayer, 0, 0);
      ctx.scale(dpr, dpr);
      const s = lay.size * 0.92;

      cells.forEach((cell, i) => {
        const [x, y] = lay.centers[i];
        if (cell.state === "scanning") {
          // A pulsing cell with a bee circling it.
          const p = (Math.sin(now / 260 + i) + 1) / 2;
          hexPath(ctx, x, y, s);
          ctx.fillStyle = `rgba(245,158,11,${0.45 + 0.45 * p})`;
          ctx.fill();
          const a = now / 420 + i;
          const bx = x + Math.cos(a) * s * 0.45;
          const by = y + Math.sin(a) * s * 0.45;
          ctx.beginPath();
          ctx.arc(bx, by, Math.max(1.5, s * 0.16), 0, Math.PI * 2);
          ctx.fillStyle = "#fde68a";
          ctx.shadowColor = "#fbbf24";
          ctx.shadowBlur = 8;
          ctx.fill();
          ctx.shadowBlur = 0;
        }
        const t = changed.get(cell.id);
        if (t !== undefined && now - t < FLASH_MS) {
          const k = (now - t) / FLASH_MS;
          hexPath(ctx, x, y, s * (1 + 0.5 * k));
          ctx.strokeStyle = STATE_COLOR[cell.state];
          ctx.globalAlpha = 1 - k;
          ctx.lineWidth = 2;
          ctx.stroke();
          ctx.globalAlpha = 1;
        }
        if (cell.id === selected || cell.id === hover) {
          hexPath(ctx, x, y, s);
          ctx.strokeStyle = cell.id === selected ? "#ffffff" : "rgba(255,255,255,0.55)";
          ctx.lineWidth = cell.id === selected ? 2.5 : 1.5;
          ctx.stroke();
        }
      });
      raf = requestAnimationFrame(draw);
    };
    raf = requestAnimationFrame(draw);
    return () => cancelAnimationFrame(raf);
  }, [width]);

  const hit = (e: React.MouseEvent): number | null => {
    const rect = canvas.current!.getBoundingClientRect();
    const mx = e.clientX - rect.left;
    const my = e.clientY - rect.top;
    let best = -1;
    let bestD = Infinity;
    lay.centers.forEach(([x, y], i) => {
      const d = (x - mx) ** 2 + (y - my) ** 2;
      if (d < bestD) {
        bestD = d;
        best = i;
      }
    });
    return best >= 0 && bestD <= (lay.size * 0.92) ** 2 ? cells[best].id : null;
  };

  const hovered = hover !== null ? cells.find((c) => c.id === hover) : undefined;

  return (
    <div ref={wrap} className="relative w-full">
      <canvas
        ref={canvas}
        style={{ width, height: lay.height }}
        className={hover !== null ? "cursor-pointer" : ""}
        onMouseMove={(e) => {
          const id = hit(e);
          setHover(id);
          const rect = canvas.current!.getBoundingClientRect();
          setTip({ x: e.clientX - rect.left, y: e.clientY - rect.top });
        }}
        onMouseLeave={() => setHover(null)}
        onClick={(e) => onSelect(hit(e))}
        role="img"
        aria-label={`Hive map of ${cells.length} cells`}
      />
      {hovered && tip && (
        <div
          className="pointer-events-none absolute z-10 max-w-xs rounded-md border border-zinc-700 bg-zinc-900/95 px-2.5 py-1.5 text-xs shadow-lg"
          style={{ left: Math.min(tip.x + 14, width - 220), top: tip.y + 14 }}
        >
          <div className="truncate font-mono text-zinc-200">{shortKey(hovered.key)}</div>
          <div className="mt-0.5 text-zinc-400">
            {STATE_LABEL[hovered.state]}
            {hovered.state === "scanning" && hovered.bee ? ` · ${beeName(hovered.bee)}` : ""}
            {hovered.confirmed > 0 ? ` · ${hovered.confirmed} confirmed` : ""}
            {hovered.suspected > 0 && hovered.state === "suspected" ? ` · ${hovered.suspected} to verify` : ""}
          </div>
        </div>
      )}
      {cells.length === 0 && (
        <div className="absolute inset-0 flex items-center justify-center text-sm text-zinc-500">Mapping the hive…</div>
      )}
    </div>
  );
}

export function Legend() {
  const order: CellState[] = ["pending", "scanning", "suspected", "issue", "bandaged", "fix_ready", "healed", "clean", "error"];
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-zinc-400">
      {order.map((s) => (
        <span key={s} className="flex items-center gap-1.5">
          <span className="inline-block h-2.5 w-2.5 rotate-45 rounded-[2px]" style={{ background: STATE_COLOR[s] }} />
          {STATE_LABEL[s]}
        </span>
      ))}
    </div>
  );
}
