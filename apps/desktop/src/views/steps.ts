// One quiet line for one or more tool steps, as the page shows them:
// "Read 6 files", "Changed 2 files +11 −1", "Read 3 files, ran 2 commands".
// Done steps say what they did; the rest are counted plainly, with how many
// are still running or did not finish. Files come only from recorded changes.

import type { LineItem, Work } from "./props";

export interface StepSummary {
  readonly text: string;
  readonly add: number;
  readonly del: number;
  readonly failed: number;
  readonly live: boolean;
  /** Every step is recorded as done. */
  readonly done: boolean;
}

const n = (k: number, one: string, many: string) => (k === 1 ? one : `${k} ${many}`);

export const isLive = (w: Work) => w.state === "running" || w.state === "waiting";
/** Running now, on evidence: the step says so, or it has output and no end yet. Waiting proves nothing ran. */
export const isRunning = (w: Work) => w.endedAt === null && (w.state === "running" || w.output != null);
export const isFailed = (w: Work) => w.state === "failed" || w.state === "denied";
/** Ended without being recorded as done or as failed. */
export const notFinished = (w: Work) => !isLive(w) && !isFailed(w) && w.state !== "ok";

const NOUN: Record<Work["category"], [string, string]> = {
  read: ["read", "reads"], edit: ["edit", "edits"], write: ["edit", "edits"], search: ["search", "searches"],
  shell: ["command", "commands"], web: ["page", "pages"], agent: ["task", "tasks"], other: ["step", "steps"],
};

function phrase(category: Work["category"], ws: readonly Work[]): string {
  if (ws.every((w) => w.state === "ok")) return donePhrase(category, ws);
  const [one, many] = NOUN[category];
  const k = ws.length;
  const count = `${k} ${k === 1 ? one : many}`;
  const live = ws.filter(isLive).length;
  const unfinished = ws.filter(notFinished).length;
  if (unfinished === k) return `${count}, not finished`;
  if (live === k) return `${count}, running`;
  return [count, live && `${live} running`, unfinished && `${unfinished} not finished`].filter(Boolean).join(", ");
}

function donePhrase(category: Work["category"], ws: readonly Work[]): string {
  const k = ws.length;
  switch (category) {
    case "read": return `read ${n(uniquePaths(ws, (w) => (w.input ? [w.input] : [])), "1 file", "files")}`;
    case "edit":
    case "write": {
      const files = new Set(ws.flatMap((w) => w.files.map((f) => f.path))).size;
      return files ? `changed ${n(files, "1 file", "files")}` : `made ${n(k, "1 edit", "edits")}`;
    }
    case "search": return k === 1 ? "searched once" : `searched ${k} times`;
    case "shell": return `ran ${n(k, "1 command", "commands")}`;
    case "web": return `opened ${n(k, "1 page", "pages")}`;
    case "agent": return `handed off ${n(k, "1 task", "tasks")}`;
    default: return `took ${n(k, "1 more step", "more steps")}`;
  }
}

// Counts distinct paths; steps without one count once each.
function uniquePaths(ws: readonly Work[], paths: (w: Work) => string[]): number {
  const seen = new Set<string>();
  let loose = 0;
  for (const w of ws) {
    const ps = paths(w);
    if (!ps.length) loose++;
    for (const p of ps) seen.add(p);
  }
  return seen.size + loose;
}

/** A step's files count as changed only when the step is recorded as done; a proposed or refused change is not one. */
export const changed = (w: Work): boolean => w.state === "ok" && w.files.length > 0;

export function summarize(ws: readonly Work[]): StepSummary {
  const done = ws.filter(changed);
  const add = done.reduce((t, w) => t + w.files.reduce((u, f) => u + f.add, 0), 0);
  const del = done.reduce((t, w) => t + w.files.reduce((u, f) => u + f.del, 0), 0);
  const failed = ws.filter(isFailed).length;
  const live = ws.some(isLive);
  const allDone = ws.every((w) => w.state === "ok");
  let text: string;
  if (ws.length === 1) text = ws[0]!.title;
  else {
    const order: Work["category"][] = [];
    const by = new Map<Work["category"], Work[]>();
    for (const w of ws) {
      const c = w.category === "write" ? "edit" : w.category;
      if (!by.has(c)) { by.set(c, []); order.push(c); }
      by.get(c)!.push(w);
    }
    const parts = order.map((c) => phrase(c, by.get(c)!));
    const s = parts.join(parts.some((p) => p.includes(",")) ? "; " : ", ");
    text = s.charAt(0).toUpperCase() + s.slice(1);
  }
  return { text, add, del, failed, live, done: allDone };
}

export type Unit =
  | { readonly kind: "item"; readonly item: LineItem }
  | { readonly kind: "steps"; readonly id: string; readonly works: readonly Work[] };

/** Steps that follow each other become one stop on the line. */
export function groupSteps(items: readonly LineItem[]): Unit[] {
  const out: Unit[] = [];
  for (const it of items) {
    const last = out[out.length - 1];
    if (it.kind === "work") {
      if (last?.kind === "steps") out[out.length - 1] = { ...last, works: [...last.works, it.work] };
      else out.push({ kind: "steps", id: it.id, works: [it.work] });
    } else out.push({ kind: "item", item: it });
  }
  return out;
}

/** The steps on the line that belong to one run. History can hold more. */
export function currentSteps(items: readonly LineItem[], runId: string | null): Work[] {
  if (!runId) return [];
  return items.flatMap((it) => (it.kind === "work" && it.runId === runId ? [it.work] : []));
}
