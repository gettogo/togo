// Selectors over a snapshot for the views. Pure functions; the same snapshot
// always gives equal results.

import type { Change, Conversation, Message, Receipt, Request, Run } from "../seam/records";
import { denyOnly, hiddenTarget } from "./inspection";
import { projectMarkOf } from "../seam/records";
import { byPosition, isMessage } from "./text";
import type {
  DraftView, Job, JobState, Line, LineEntry, Project, QuestionView, Snapshot, Stored, Text,
} from "./view";

type Index = {
  conversations: Conversation[]
  runs: Map<string, Run[]>
  requests: Map<string, Request[]>
  receipts: Receipt[]
  unreadableRequests: Set<string>
}

const all = <T extends Stored["kind"]>(s: Snapshot, kind: T) =>
  [...s.rows.values()].filter((r): r is Extract<Stored, { kind: T }> => r.kind === kind)

const push = <V>(m: Map<string, V[]>, k: string, v: V) => {
  const list = m.get(k)
  if (list) list.push(v)
  else m.set(k, [v])
}

function index(s: Snapshot): Index {
  const runs = new Map<string, Run[]>()
  const requests = new Map<string, Request[]>()
  for (const r of all(s, "run")) push(runs, r.conversationId, r)
  for (const r of all(s, "request")) push(requests, r.conversationId, r)
  const unreadableRequests = new Set<string>()
  for (const u of all(s, "unreadable")) if (u.key?.kind === "request") unreadableRequests.add(u.key.id)
  return { conversations: all(s, "conversation"), runs, requests, receipts: all(s, "receipt"), unreadableRequests }
}

// A request asked now: pending in the conversation's current generation.
// Its run need not be the active one: a question can sit on a run of its
// own and stay open while another turn runs. Anything else is history.
const current = (c: Conversation, r: Request) =>
  r.conversationId === c.id && r.generation === c.generation
  && (r.state === "open" || r.state === "claimed" || r.state === "uncertain")

// Requests that wait for a person: current, and open or in doubt.
const waiting = (c: Conversation, r: Request) =>
  current(c, r) && (r.state === "open" || r.state === "uncertain")

// The most recently ended run: latest endedAt, then startedAt, then id bytes.
export function lastRun(runs: Run[]): Run | null {
  const bytes = (s: string) => new TextEncoder().encode(s)
  const cmpBytes = (a: string, b: string) => {
    const x = bytes(a), y = bytes(b)
    for (let i = 0; i < Math.min(x.length, y.length); i++) if (x[i] !== y[i]) return x[i]! - y[i]!
    return x.length - y.length
  }
  let best: Run | null = null
  for (const r of runs) {
    if (r.endedAt === null) continue
    if (best === null) { best = r; continue }
    const c = Date.parse(r.endedAt) - Date.parse(best.endedAt!)
      || Date.parse(r.startedAt) - Date.parse(best.startedAt) || cmpBytes(r.id, best.id)
    if (c > 0) best = r
  }
  return best
}

function jobState(c: Conversation, needsYou: boolean, active: Run | null, last: Run | null): JobState {
  if (needsYou) return "needsYou"
  if (c.availability === "offline" || c.availability === "unknown") return "offline"
  if (active) return active.phase === "waiting" ? "waiting" : "running"
  // Only a recorded outcome is claimed; anything else says "Updated".
  if (last?.phase === "completed" || last?.phase === "failed" || last?.phase === "stopped") return last.phase
  return "updated"
}

// Jobs by project. Within a project the ones that need a person come first,
// then the most recently updated. Projects with waiting work come first.
export function jobs(s: Snapshot): Project[] {
  const ix = index(s)
  const byProject = new Map<string, Project>()
  for (const c of ix.conversations) {
    if (c.supersededBy !== undefined) continue
    const runs = ix.runs.get(c.id) ?? []
    const requests = (ix.requests.get(c.id) ?? []).filter((r) => waiting(c, r) && !ix.unreadableRequests.has(r.id))
    const activeRun = runs.find((r) => r.id === c.activeRunId && r.generation === c.generation) ?? null
    const last = lastRun(runs)
    const needsYou = requests.length > 0
    const d = s.drafts.get(c.id)
    const job: Job = {
      conversation: c, needsYou, requests, activeRun, lastRun: last,
      state: jobState(c, needsYou, activeRun, last),
      hasDraft: (d?.unsaved ?? d?.saved?.text ?? "") !== "",
    }
    const p = byProject.get(c.projectId) ?? { projectId: c.projectId, name: c.projectName ?? null, mark: projectMarkOf(c), jobs: [], needsYou: 0 }
    p.jobs.push(job)
    if (needsYou) p.needsYou++
    if (p.name === null && c.projectName !== undefined) p.name = c.projectName
    if (p.mark === null) p.mark = projectMarkOf(c)
    byProject.set(c.projectId, p)
  }
  const recent = (j: Job) => Date.parse(j.conversation.updatedAt)
  const projects = [...byProject.values()]
  for (const p of projects) {
    p.jobs.sort((a, b) => Number(b.needsYou) - Number(a.needsYou) || recent(b) - recent(a)
      || a.conversation.id.localeCompare(b.conversation.id))
  }
  const newest = (p: Project) => Math.max(...p.jobs.map(recent))
  return projects.sort((a, b) => Number(b.needsYou > 0) - Number(a.needsYou > 0) || newest(b) - newest(a)
    || a.projectId.localeCompare(b.projectId))
}

// Follows merges to the conversation that now holds the work.
export function redirect(s: Snapshot, conversationId: string): string {
  const seen = new Set<string>()
  let id = conversationId
  for (;;) {
    const c = s.rows.get(`conversation\u0000${id}`)
    if (c?.kind !== "conversation" || c.supersededBy === undefined || seen.has(id)) return id
    seen.add(id)
    id = c.supersededBy
  }
}

function textOf(s: Snapshot, m: Message): Text | null {
  const b = s.bodies.get(m.id)
  if (b && b.rev === m.rev) {
    if (b.state === "loading") return { state: "loading" }
    if (b.state === "failed") return { state: "failed", error: b.error }
    return { state: "ready", text: b.text }
  }
  if (m.body !== undefined) return { state: "ready", text: m.body }
  if (m.bodyRef !== undefined) return { state: "loading" }
  return null
}

// One conversation's line: messages by position with history pages before
// the live ones, each request after the message that asks it, each run
// after its last message. Unplaced requests and runs close the line.
export function line(s: Snapshot, conversationId: string): Line {
  const row = s.rows.get(`conversation\u0000${conversationId}`)
  const conversation = row?.kind === "conversation" ? row : null
  const history = s.history.get(conversationId) ?? null
  const messages = new Map<string, { m: Message, live: boolean }>()
  for (const r of history?.entries.values() ?? []) {
    if (isMessage(r) && !s.rows.has(`message\u0000${r.id}`)) messages.set(r.id, { m: r, live: false })
  }
  const unreadable: LineEntry[] = []
  for (const r of s.rows.values()) {
    if (isMessage(r) && r.conversationId === conversationId) messages.set(r.id, { m: r, live: true })
  }
  for (const r of history?.entries.values() ?? []) if (r.kind === "unreadable") unreadable.push(r)
  const sorted = [...messages.values()].sort((a, b) => byPosition(a.m, b.m))
  const requests = all(s, "request").filter((r) => r.conversationId === conversationId)
  const runs = all(s, "run").filter((r) => r.conversationId === conversationId)
  const lastOfRun = new Map<string, string>()
  for (const { m } of sorted) if (m.runId !== undefined) lastOfRun.set(m.runId, m.id)

  const entries: LineEntry[] = [...unreadable]
  const placed = new Set<string>()
  for (const { m, live } of sorted) {
    // A retry reuses the message. Only its current command can explain
    // the hold, and that receipt can change without a new message revision.
    const r = m.commandId && s.rows.get(`receipt\u0000${m.commandId}`)
    const receipt = r && r.kind === "receipt" && r.messageId === m.id && r.conversationId === m.conversationId ? r : null
    entries.push({ kind: "message", message: m, text: textOf(s, m), live, ...(receipt ? { receipt } : {}) })
    for (const r of requests) if (m.requestId === r.id && !placed.has(r.id)) { entries.push({ kind: "request", request: r }); placed.add(r.id) }
    for (const r of runs) if (lastOfRun.get(r.id) === m.id) { entries.push({ kind: "run", run: r }); placed.add(r.id) }
  }
  for (const r of runs) if (!placed.has(r.id)) entries.push({ kind: "run", run: r })
  for (const r of requests) if (!placed.has(r.id)) entries.push({ kind: "request", request: r })

  // While history is loading the records are only a beginning; when it is
  // unavailable the end is unknown. Neither names a current message.
  const cut = conversation?.history === "loading" || conversation?.history === "unavailable"
  const last = sorted.at(-1)?.m.id ?? null
  const named = conversation?.latestMessageId
  const current = cut ? null : named !== undefined ? (messages.has(named) ? named : null) : last
  const canLoadOlder = sorted.length > 0 && !(history?.done ?? false) && !(history?.loading ?? false)
    && !(history?.refreshing ?? false)
    && s.sync === "live"
  return { conversation, entries, current, history, canLoadOlder }
}

// Where to keep reading when the line changed under the reader: the anchor
// message if it is still there, else the nearest later message, else null.
export function anchorFor(l: Line, messageId: string, position: string): string | null {
  const target = BigInt(position)
  let later: Message | null = null
  for (const e of l.entries) {
    if (e.kind !== "message") continue
    if (e.message.id === messageId) return messageId
    const p = BigInt(e.message.position)
    if (p > target && (later === null || p < BigInt(later.position))) later = e.message
  }
  return later?.id ?? null
}

// Earlier helpers sent the whole OMP dialog, including its Other row and
// optional field. The workspace can only press one fixed choice. Keep the
// original record for history and use the same offer for display and send.
export function offeredRequest(r: Request, agent: string): Request {
  if (agent !== "omp" || r.action.kind !== "question" || r.state !== "open" || r.responseMode !== "live") return r
  if (!r.form) return { ...r, choices: (r.choices ?? []).filter((c) => !c.acceptsText) }
  const [field] = r.form.questions
  if (!field || r.form.questions.length !== 1 || field.multi || field.when || field.options.length < 2)
    return { ...r, responseMode: "terminal" }
  return { ...r, form: { questions: [{ ...field, allowText: false, required: true }] } }
}

// One request as the facing page shows it, open or closed.
export function question(s: Snapshot, requestId: string): QuestionView | null {
  const live = s.rows.get(`request\u0000${requestId}`)
  const request = live?.kind === "request" ? live : s.gone.get(requestId)
  if (!request) return null
  const gone = live?.kind !== "request"
  const phase = gone ? "closed" : request.state === "open" ? "open"
    : request.state === "uncertain" || request.state === "claimed" ? "uncertain" : "closed"
  const receipt = all(s, "receipt").find((r) => r.requestId === requestId) ?? null
  const c = s.rows.get(`conversation\u0000${request.conversationId}`)
  const active = !gone && c?.kind === "conversation" && current(c, request)
  const shown = active ? offeredRequest(request, c.agent) : request
  return {
    request: shown, phase, gone, receipt,
    current: active,
    outcome: !gone && request.state === "answered" ? request.outcome ?? null : null,
    terminalOnly: shown.responseMode === "terminal",
  }
}

// The question to put beside a conversation: the first open one in the
// current generation, else null.
export function openQuestion(s: Snapshot, conversationId: string): QuestionView | null {
  const c = s.rows.get(`conversation\u0000${conversationId}`)
  if (c?.kind !== "conversation") return null
  const open = all(s, "request").filter((r) => r.conversationId === conversationId && waiting(c, r))
  const placeOf = (r: Request) => {
    const m = all(s, "message").find((x) => x.requestId === r.id)
    return m ? BigInt(m.position) : 0n
  }
  open.sort((a, b) => (placeOf(a) < placeOf(b) ? -1 : placeOf(a) > placeOf(b) ? 1 : a.id.localeCompare(b.id)))
  return open[0] ? question(s, open[0].id) : null
}

// The request as this window may answer it now, or null: its revision and
// the answer IDs the helper offers. Anything in doubt keeps it off.
export function answerable(s: Snapshot, requestId: string): { rev: string, choices: string[] } | null {
  if (!s.answering || s.connection?.phase !== "following" || decisionsBlocked(s, requestId)) return null
  const row = s.rows.get(`request\u0000${requestId}`)
  if (row?.kind !== "request" || row.state !== "open") return null
  const c = s.rows.get(`conversation\u0000${row.conversationId}`)
  if (c?.kind !== "conversation" || !current(c, row) || !c.actions.includes("answer")) return null
  const r = offeredRequest(row, c.agent)
  if (r.responseMode !== "live") return null
  if (c.activeRunId && c.activeRunId !== r.runId) return null
  const a = s.answers.get(requestId)
  if (a && a.rev === r.rev && (a.phase === "sending" || a.phase === "sent" || a.phase === "unknown")) return null
  if (hiddenTarget(r.action)) return null
  if (denyOnly(r.action)) {
    const choices = (r.choices ?? []).filter((x) => x.role === "deny" && !x.acceptsText).map((x) => x.id)
    return choices.length ? { rev: r.rev, choices } : null
  }
  if (r.form) return r.form.questions.some((q) => q.secret) ? null : { rev: r.rev, choices: [] }
  const choices = (r.choices ?? []).filter((x) => !x.acceptsText || r.action.kind === "question").map((x) => x.id)
  return choices.length ? { rev: r.rev, choices } : null
}

// Whether answers in this scope must stay off: a request could not be read.
export function decisionsBlocked(s: Snapshot, requestId?: string): boolean {
  if (s.incomplete || s.sync !== "live") return true
  return requestId !== undefined && s.rows.get(`request\u0000${requestId}`)?.kind === "unreadable"
}

// The change a run recorded for a file, under the path the run named it by.
export function changeFor(s: Snapshot, conversationId: string, runId: string, path: string): Change | undefined {
  for (const r of s.rows.values()) {
    if (r.kind === "change" && r.conversationId === conversationId && r.runId === runId && r.path === path) return r
  }
  return undefined
}

export function draft(s: Snapshot, conversationId: string): DraftView {
  const d = s.drafts.get(conversationId)
  const saved = d?.saved ?? null
  return {
    conversationId, saved,
    text: d?.unsaved ?? saved?.text ?? "",
    dirty: d?.unsaved != null,
    saving: d?.saving ?? false,
    conflict: d?.conflict ?? null,
    kept: d?.conflict != null && d.conflict.aside !== undefined && d.conflict.aside === d.unsaved,
    third: d?.third ?? false,
    error: d?.error ?? null,
  }
}
