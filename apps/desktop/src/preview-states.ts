// Reshapes the sample's copy for looking at the window's states in a
// browser, in development only. ?shape=empty shows a machine with no jobs,
// ?shape=unreadable damages two records as a broken copy would,
// ?shape=many,200,10000 adds 200 jobs and a conversation of 10,000
// messages, to measure scrolling, and ?shape=ask lets a question arrive in
// the retry counter job three seconds in (with ?play, so the clock runs).

import type { Port } from "./seam/port";
import type { Conversation, Message, Row, Run } from "./seam/records";
import type { Entry, Event } from "./seam/types";

type Shape = { kind: "empty" } | { kind: "unreadable" } | { kind: "ask" } | { kind: "many"; jobs: number; messages: number };

export function shapeAsked(value: string | null): Shape | null {
  if (!value) return null;
  const [kind, a, b] = value.split(",");
  if (kind === "empty" || kind === "unreadable" || kind === "ask") return { kind };
  if (kind === "many") return { kind, jobs: clamp(Number(a ?? 200), 0, 2000), messages: clamp(Number(b ?? 10000), 0, 50000) };
  return null;
}

const clamp = (n: number, lo: number, hi: number) => (Number.isFinite(n) ? Math.min(hi, Math.max(lo, Math.floor(n))) : lo);

const MARKS = ["atlas", "harbor", "ledger", "meadow", "portico", "brook", "loom", "relay", "quarry", "petal", "kite", "grove", "pulse", "tide", "frame", "swiftlet"];
const AGENTS = ["opencode", "omp", "pi", "claude", "codex"];
const WORDS = "The export spends most of its time in the second pass, where each row is formatted twice. Measuring from the first thousand rows would bring it back to about twenty minutes. Nothing else changes.";

function many(jobs: number, messages: number, now: number): Row[] {
  const at = (ms: number) => new Date(Math.floor((now - ms) / 1000) * 1000).toISOString().replace(".000Z", "Z");
  const rows: Row[] = [];
  for (let i = 0; i < jobs; i++) {
    const id = `many-${i}`;
    const mark = MARKS[i % 16]!;
    const ended = i % 3 !== 0;
    const run: Run = { kind: "run", id: `${id}-u`, rev: "1", conversationId: id, generation: "g1", startedAt: at(60_000 * (i + 5)), endedAt: ended ? at(60_000 * (i + 1)) : null, phase: ended ? "completed" : "running" };
    const conv: Conversation = {
      kind: "conversation", id, rev: "1", projectId: `p-many-${i % 24}`, projectName: `${mark}-${Math.floor(i / 16)}`,
      projectMark: { mark, tint: mark }, updatedAt: at(60_000 * (i + 1)), title: `Job ${i + 1}: tidy the module ${i + 1}`,
      agent: AGENTS[i % 5]!, route: "terminal", generation: "g1", availability: "online", actions: ["send"], history: "complete",
      ...(ended ? {} : { activeRunId: run.id }),
    };
    rows.push(conv, run);
  }
  if (messages > 0) {
    const id = "many-long";
    rows.push({
      kind: "conversation", id, rev: "1", projectId: "p-long", projectName: "long", projectMark: { mark: "tide", tint: "tide" },
      updatedAt: at(0), title: `A conversation of ${messages} messages`, agent: "claude", route: "terminal", generation: "g1",
      availability: "online", actions: ["send"], history: "complete",
    });
    for (let k = 1; k <= messages; k++) {
      const m: Message = {
        kind: "message", id: `${id}-${k}`, rev: "1", conversationId: id, at: at((messages - k) * 30_000), position: String(k),
        author: k % 2 ? "user" : "agent", state: "complete",
        body: k % 2 ? `Question ${k}: why is the nightly export slower?` : `${k}. ${WORDS}${k % 10 === 0 ? "\n- one `step`\n- **two** steps" : ""}`,
      };
      rows.push(m);
    }
  }
  return rows;
}

function reshape(entries: Entry[], shape: Shape, extra: Row[] | null): Entry[] {
  if (shape.kind === "ask") return entries;
  if (shape.kind === "empty") return entries.filter((e) => e.kind !== "conversation" && e.kind !== "request" && e.kind !== "run" && e.kind !== "message");
  if (shape.kind === "unreadable") {
    // One job and one message of the invoice job arrive damaged.
    return entries.map((e) => (e.kind !== "unreadable" && ((e.kind === "conversation" && e.id === "c09") || (e.kind === "message" && e.id === "c01-m3")) ? { kind: "unreadable", key: { kind: e.kind, id: e.id } } : e));
  }
  return extra ? [...entries, ...extra] : entries;
}

/** Wraps the sample's port so every copy and batch arrives in the asked shape. */
export function shaped(port: Port, shape: Shape): Port {
  const extra = shape.kind === "many" ? many(shape.jobs, shape.messages, Date.now()) : null;
  return {
    ...port,
    subscribe: (listener) => port.subscribe((e: Event) => {
      if (e.type === "copy" || e.type === "batch") {
        // Extra rows join the last part of a copy only, once per copy.
        const add = e.type === "copy" && e.last ? extra : null;
        listener({ ...e, entries: reshape(e.entries, shape, add) });
      } else listener(e);
    }),
  };
}
