// A small stand-in for the data side's store, so the window can be seen with
// moving sample data before that store is merged. It folds the port's events
// into a snapshot and answers the same selector shapes as src/data/view.ts.
// Replace it with the real store; nothing else in the views depends on it.

import type { Port } from "../seam/port";
import type { Message, Request, Row } from "../seam/records";
import type { Entry, Event, Key, Local, State } from "../seam/types";
import type { DraftState, HelperChange, Job, JobState, Line, LineEntry, Project, QuestionView, Stored } from "../data/view";

const keyOf = (k: Key) => `${k.kind}\u0000${k.id}`;
const keyOfEntry = (e: Entry): string | null => (e.kind === "unreadable" ? (e.key ? keyOf(e.key) : null) : keyOf(e));

export class StandIn {
  rows = new Map<string, Stored>();
  gone = new Map<string, Request>();
  drafts = new Map<string, DraftState>();
  bodies = new Map<string, { rev: string; text: string | null }>();
  older = new Map<string, { items: Message[]; next: string | null; loading: boolean; done: boolean }>();
  connection: State | null = null;
  helperChange: HelperChange | null = null;
  private stream: string | null = null;
  private staging: Entry[] = [];
  private listeners = new Set<() => void>();
  private version = 0;
  private timers = new Map<string, ReturnType<typeof setTimeout>>();

  constructor(private port: Port) {}

  subscribe = (f: () => void) => {
    this.listeners.add(f);
    return () => this.listeners.delete(f);
  };
  getVersion = () => this.version;
  private changed() {
    this.version++;
    this.listeners.forEach((f) => f());
  }

  async start() {
    this.stream = null;
    const reply = await this.port.subscribe((e) => this.onEvent(e));
    if ("ok" in reply) this.stream = reply.stream;
  }

  private onEvent(e: Event) {
    this.stream ??= e.stream;
    void this.port.ack({ stream: e.stream, seq: e.seq });
    if (e.type === "connection") this.connection = e.state;
    else if (e.type === "helperChange") this.helperChange = { knownHostId: e.knownHostId, newHostId: e.newHostId, encounter: e.encounter };
    else if (e.type === "reset") void this.start();
    else if (e.type === "copy") {
      this.connection = e.state;
      this.staging.push(...e.entries);
      for (const d of e.drafts) this.putDraft(d);
      if (e.last) {
        const next = new Map<string, Stored>();
        for (const x of this.staging) { const k = keyOfEntry(x); if (k) next.set(k, x as Stored); }
        for (const [k, v] of this.rows) if (v.kind === "request" && !next.has(k)) this.gone.set(v.id, v);
        this.rows = next;
        this.staging = [];
      } else return;
    } else if (e.type === "batch") {
      for (const x of e.entries) { const k = keyOfEntry(x); if (k) this.rows.set(k, x as Stored); }
      for (const k of e.remove) {
        const old = this.rows.get(keyOf(k));
        if (old?.kind === "request") this.gone.set(old.id, old);
        this.rows.delete(keyOf(k));
      }
      for (const g of e.grow) {
        const m = this.rows.get(keyOf(g.key));
        if (m?.kind !== "message") continue;
        if (m.item?.kind === "assistant" && m.item.assistant.text.length === g.from) {
          this.rows.set(keyOf(g.key), { ...m, rev: g.rev, item: { ...m.item, assistant: { ...m.item.assistant, text: m.item.assistant.text + g.text } } } as Message);
        } else if (m.body !== undefined && m.body.length === g.from) {
          this.rows.set(keyOf(g.key), { ...m, rev: g.rev, body: m.body + g.text } as Message);
        }
      }
      for (const d of e.drafts) this.putDraft(d);
    }
    this.changed();
  }

  private putDraft(d: Local) {
    const cur = this.drafts.get(d.conversationId);
    const dirty = cur?.unsaved != null && cur.unsaved !== d.text;
    // Another window changed it while text typed here is unsaved: keep both.
    this.drafts.set(d.conversationId, { saved: d, unsaved: dirty ? cur!.unsaved : null, saving: false, conflict: dirty ? d : null, error: null });
  }

  edit(conversationId: string, text: string) {
    const cur = this.drafts.get(conversationId) ?? { saved: null, unsaved: null, saving: false, conflict: null, error: null };
    this.drafts.set(conversationId, { ...cur, unsaved: text });
    this.changed();
    clearTimeout(this.timers.get(conversationId));
    if (!cur.conflict) this.timers.set(conversationId, setTimeout(() => void this.save(conversationId), 600));
  }

  async save(conversationId: string, base?: string | null) {
    const cur = this.drafts.get(conversationId);
    if (!cur || cur.unsaved == null || !this.stream) return;
    this.drafts.set(conversationId, { ...cur, saving: true });
    this.changed();
    const r = await this.port.draft({ stream: this.stream, conversationId, base: base !== undefined ? base : cur.saved?.rev ?? null, text: cur.unsaved });
    const now = this.drafts.get(conversationId)!;
    if ("saved" in r) this.drafts.set(conversationId, { saved: r.saved, unsaved: now.unsaved === cur.unsaved ? null : now.unsaved, saving: false, conflict: null, error: null });
    else if ("error" in r && r.error === "conflict") this.drafts.set(conversationId, { ...now, saving: false, conflict: r.current });
    else this.drafts.set(conversationId, { ...now, saving: false, error: "error" in r ? r.error : null });
    this.changed();
  }

  resolve(conversationId: string, keep: "mine" | "theirs") {
    const cur = this.drafts.get(conversationId);
    if (!cur?.conflict) return;
    if (keep === "theirs") {
      this.drafts.set(conversationId, { saved: cur.conflict, unsaved: null, saving: false, conflict: null, error: null });
      this.changed();
    } else {
      const base = cur.conflict.rev;
      this.drafts.set(conversationId, { ...cur, saved: cur.conflict, conflict: null });
      void this.save(conversationId, base);
    }
  }

  async loadOlder(conversationId: string) {
    const h = this.older.get(conversationId) ?? { items: [], next: null, loading: false, done: false };
    if (h.loading || h.done || !this.stream) return;
    const first = this.line(conversationId).entries.find((e) => e.kind === "message");
    if (!first || first.kind !== "message") return;
    this.older.set(conversationId, { ...h, loading: true });
    this.changed();
    const r = await this.port.older({ stream: this.stream, conversationId, before: first.message.id });
    const items = "items" in r ? (r.items.filter((x) => x.kind === "message") as Message[]) : [];
    this.older.set(conversationId, { items: [...items, ...h.items], next: null, loading: false, done: !("items" in r) || !r.next });
    this.changed();
  }

  private all<K extends Row["kind"]>(kind: K): Extract<Row, { kind: K }>[] {
    const out: Extract<Row, { kind: K }>[] = [];
    for (const r of this.rows.values()) if (r.kind === kind) out.push(r as Extract<Row, { kind: K }>);
    return out;
  }

  projects(): Project[] {
    const runs = this.all("run");
    const reqs = this.all("request");
    const by = new Map<string, Project>();
    for (const c of this.all("conversation")) {
      const requests = reqs.filter((r) => r.conversationId === c.id && r.generation === c.generation && (r.state === "open" || r.state === "claimed" || r.state === "uncertain"));
      const mine = runs.filter((r) => r.conversationId === c.id).sort((a, b) => a.startedAt.localeCompare(b.startedAt));
      const activeRun = mine.find((r) => r.id === c.activeRunId) ?? null;
      const lastRun = [...mine].reverse().find((r) => r.endedAt) ?? null;
      const needsYou = requests.some((r) => r.state === "open");
      const state: JobState =
        needsYou ? "needsYou" : c.availability === "offline" ? "offline" : activeRun ? (activeRun.phase === "waiting" ? "waiting" : "running") :
        lastRun?.phase === "completed" ? "completed" : lastRun?.phase === "failed" ? "failed" : lastRun?.phase === "stopped" ? "stopped" : "updated";
      const job: Job = { conversation: c, needsYou, requests, activeRun, lastRun, state, hasDraft: this.drafts.has(c.id) };
      const p = by.get(c.projectId) ?? { projectId: c.projectId, name: c.projectName ?? null, jobs: [], needsYou: 0 };
      p.jobs.push(job);
      if (needsYou) p.needsYou++;
      by.set(c.projectId, p);
    }
    return [...by.values()];
  }

  unreadable(): number {
    let n = 0;
    for (const r of this.rows.values()) if (r.kind === "unreadable") n++;
    return n;
  }

  line(conversationId: string): Line {
    const conversation = (this.rows.get(keyOf({ kind: "conversation", id: conversationId })) as Line["conversation"]) ?? null;
    const live = this.all("message").filter((m) => m.conversationId === conversationId);
    const ids = new Set(live.map((m) => m.id));
    const h = this.older.get(conversationId);
    const msgs = [...(h?.items.filter((m) => !ids.has(m.id)) ?? []), ...live].sort((a, b) => (BigInt(a.position) < BigInt(b.position) ? -1 : 1));
    const entries: LineEntry[] = msgs.map((m) => ({
      kind: "message", message: m, live: m.state === "streaming",
      text: m.body !== undefined ? { state: "ready", text: m.body } : m.bodyRef ? this.body(m) : null,
    }));
    const referenced = new Set(msgs.map((m) => m.requestId).filter(Boolean));
    for (const r of this.all("request")) if (r.conversationId === conversationId && !referenced.has(r.id)) entries.push({ kind: "request", request: r });
    for (const r of this.all("run")) if (r.conversationId === conversationId && r.endedAt) entries.push({ kind: "run", run: r });
    // Positions start at 1, so a first message above 1 means older ones exist.
    const archived = msgs.length > 0 && BigInt(msgs[0]!.position) > 1n;
    return {
      conversation, entries, current: msgs[msgs.length - 1]?.id ?? null,
      history: h ? { anchor: null, entries: new Map(), next: null, loading: h.loading, done: h.done, error: null } : null,
      canLoadOlder: archived && !(h?.done ?? false),
    };
  }

  // A body by reference is asked for once per revision; a late reply for an old revision is dropped.
  private body(m: Message): { state: "ready"; text: string } | { state: "loading" } {
    const b = this.bodies.get(m.id);
    if (b?.rev === m.rev) return b.text === null ? { state: "loading" } : { state: "ready", text: b.text };
    this.bodies.set(m.id, { rev: m.rev, text: null });
    if (this.stream) {
      void this.port.body({ stream: this.stream, messageId: m.id, rev: m.rev }).then((r) => {
        if ("body" in r && this.bodies.get(m.id)?.rev === r.rev) {
          this.bodies.set(m.id, { rev: r.rev, text: r.body });
          this.changed();
        }
      });
    }
    return { state: "loading" };
  }

  question(id: string): QuestionView | null {
    const live = this.rows.get(keyOf({ kind: "request", id }));
    const request = live?.kind === "request" ? live : this.gone.get(id);
    if (!request) return null;
    const gone = !live;
    const open = !gone && (request.state === "open" || request.state === "claimed");
    return {
      request, gone, outcome: request.outcome ?? null, receipt: null, terminalOnly: request.responseMode === "terminal",
      phase: open ? "open" : request.state === "uncertain" ? "uncertain" : "closed",
    };
  }
}
