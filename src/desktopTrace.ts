import { escapeHtml as esc } from "./i18n";

const phases = {
  waiting: "待确认", running: "执行中", done: "已返回",
  failed: "失败", denied: "已拒绝", stopped: "已停止"
};
export interface ToolActivity {
  step: number;
  index: number;
  phase: keyof typeof phases;
  label: string;
  source: "summary" | "model" | "action";
  purpose: string;
  command?: string | null;
}

// Keep commands in manager memory only. Do not include them in notes, exports or sync.
type Run = { rows: ToolActivity[]; open: Set<string> };
const runs = new Map<string, Run>();
const rowKey = (r: ToolActivity) => r.step + "-" + r.index;
const active = (r: ToolActivity) => r.phase === "waiting" || r.phase === "running";

export function recordToolActivity(id: string, entry: ToolActivity) {
  const run = runs.get(id) ?? { rows: [] as ToolActivity[], open: new Set<string>() };
  const last = run.rows.at(-1);
  if (last && rowKey(last) === rowKey(entry) && active(last)) run.rows.pop();
  run.rows.push(entry);
  if (run.rows.length > 500) run.open.delete(rowKey(run.rows.shift()!));
  runs.delete(id);
  runs.set(id, run);
  if (runs.size > 32) runs.delete(runs.keys().next().value!);
}

function detail(id: string, run: Run, key: string, title: string, content: string) {
  return `<details data-trace-id="${esc(id)}" data-trace-key="${key}" ${run.open.has(key) ? "open" : ""}>
    <summary>${title}</summary>${content}</details>`;
}

document.addEventListener("toggle", event => {
  const el = event.target;
  if (!(el instanceof HTMLDetailsElement) || !el.isConnected) return;
  const {traceId, traceKey} = el.dataset;
  if (!traceId || !traceKey) return;
  const open = runs.get(traceId)?.open;
  if (el.open) open?.add(traceKey);
  else open?.delete(traceKey);
}, true);

export function renderToolActivity(id: string, status: string): string {
  const run = runs.get(id);
  if (!run) return "";
  const live = ["streaming","sending","waiting_approval","queued"].includes(status);
  const row = (r: ToolActivity) => {
    const phase = !live && active(r) ? "stopped" : r.phase;
    const source = r.source === "summary" ? "公开摘要" : "本步目的";
    const summary = r.purpose ? `<div class="dt-purpose"><b>${source}</b>${esc(r.purpose)}</div>` : "";
    const cmd = r.command ? detail(id, run, rowKey(r), "查看命令", `<pre>${esc(r.command)}</pre>`) : "";
    return `<div class="dt-row"><div class="dt-line"><b>第 ${r.step} 步${r.index ? " · " + (r.index + 1) : ""}</b>
      <span class="dt-phase dt-${phase}">${phases[phase]}</span><span>${esc(r.label)}</span></div>${summary}${cmd}</div>`;
  };
  const rows = run.rows.slice();
  const latest = live ? row(rows.pop()!) : "";
  const history = rows.length ? detail(id,run,"all",`执行记录 · ${rows.length} 项`,
    `<div class="dt-list">${rows.reverse().map(row).join("")}</div>`) : "";
  return `<section class="desktop-trace" aria-label="电脑操作进度">${latest}${history}</section>`;
}
