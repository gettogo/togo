// One quiet line for one or more tool steps, as the page shows them:
// "Read 6 files", "Changed 2 files +11 −1", "Read 3 files, ran 2 commands".

import type { LineItem, Work } from "./props";

export interface StepSummary {
  readonly text: string;
  readonly add: number;
  readonly del: number;
  readonly failed: number;
  readonly live: boolean;
}

const n = (k: number, one: string, many: string) => (k === 1 ? one : `${k} ${many}`);

function phrase(category: Work["category"], ws: readonly Work[]): string {
  const k = ws.length;
  switch (category) {
    case "read": return `read ${n(uniquePaths(ws, (w) => (w.input ? [w.input] : [])), "1 file", "files")}`;
    case "edit":
    case "write": return `changed ${n(uniquePaths(ws, (w) => (w.files.length ? w.files.map((f) => f.path) : w.input ? [w.input] : [])), "1 file", "files")}`;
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

export function summarize(ws: readonly Work[]): StepSummary {
  const add = ws.reduce((t, w) => t + w.files.reduce((u, f) => u + f.add, 0), 0);
  const del = ws.reduce((t, w) => t + w.files.reduce((u, f) => u + f.del, 0), 0);
  const failed = ws.filter((w) => w.state === "failed" || w.state === "denied").length;
  const live = ws.some((w) => w.state === "running" || w.state === "waiting");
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
    const s = order.map((c) => phrase(c, by.get(c)!)).join(", ");
    text = s.charAt(0).toUpperCase() + s.slice(1);
  }
  return { text, add, del, failed, live };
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

/** The steps since the last prompt: what the current or latest run did. */
export function currentSteps(items: readonly LineItem[]): Work[] {
  let from = 0;
  items.forEach((it, i) => { if (it.kind === "prompt") from = i; });
  return items.slice(from).flatMap((it) => (it.kind === "work" ? [it.work] : []));
}
