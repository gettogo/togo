// Workspace records as the helper sends them, unchanged. Mirrors the union in
// protocol/v1/workspace/record.schema.json, optional fields included.

import type { HarnessItem, HarnessQuestion, HarnessStatus, Inspection, Timestamp } from "./harness";
import {
  array, bool, has, harnessItem, harnessStatus, id, int, nullable, object, oneOf, pattern, position,
  timestamp, requestForm, inspectionSource, inspectedText, subjectKind, type Check,
} from "./check";

export type { HarnessItem, HarnessStatus, Timestamp } from "./harness";

// The sixteen project marks. A mark's name also names the colour drawn with
// it; projectMark.tint says which colour the project's mark takes.
export const PROJECT_MARKS = [
  "atlas", "harbor", "ledger", "meadow", "portico", "brook", "loom", "relay",
  "quarry", "petal", "kite", "grove", "pulse", "tide", "frame", "swiftlet",
] as const
export type MarkName = typeof PROJECT_MARKS[number]
export type ProjectMark = { mark: MarkName, tint: MarkName }

export type Conversation = {
  kind: "conversation", id: string, rev: string, projectId: string, projectName?: string,
  // As sent; read it with projectMarkOf.
  projectMark?: unknown,
  updatedAt: Timestamp, title: string, agent: string, route: "terminal" | "direct",
  generation: string, availability: "online" | "offline" | "ended" | "unknown",
  actions: string[], status?: HarnessStatus, sessionId?: string, activeRunId?: string,
  latestMessageId?: string, readThroughId?: string, supersededBy?: string,
  history?: "loading" | "complete" | "partial" | "unavailable", historyReason?: string,
}

export type Draft = {
  kind: "draft", id: string, rev: string, conversationId: string, text: string,
  replyTo?: string, attachmentIds?: string[],
}

export type RunPhase =
  | "starting" | "running" | "waiting" | "stopping" | "completed" | "stopped" | "failed" | "unknown"

export type Run = {
  kind: "run", id: string, rev: string, conversationId: string, generation: string,
  startedAt: Timestamp, endedAt: Timestamp | null, phase: RunPhase,
  causeMessageId?: string, reason?: string,
}

export type RequestState = "open" | "claimed" | "answered" | "expired" | "cancelled" | "uncertain"
export type Choice = { id: string, label: string, detail?: string, acceptsText?: boolean, role?: "allow" | "deny" | "other" }
export type Outcome = { decision: "allowed" | "denied" | "answered", choiceId?: string }

export type Request = {
  kind: "request", id: string, rev: string, conversationId: string, generation: string,
  runId: string, question: string,
  action: {
    kind: string, target: string, command?: string,
    // A kind this version does not know is shown as an unproven summary.
    subjectKind?: Inspection["kind"] | (string & {}), source?: Inspection["source"], omittedBytes?: number, redacted?: boolean,
  },
  choices?: Choice[], form?: { questions: HarnessQuestion[] },
  state: RequestState, responseMode: "live" | "message" | "terminal",
  unanswerable?: string, expiresAt?: string, commandId?: string, outcome?: Outcome,
}

type MessageBase = {
  kind: "message", id: string, rev: string, conversationId: string, at: Timestamp,
  position: string, author: string,
  state: "queued" | "streaming" | "complete" | "withdrawn" | "interrupted" | "uncertain",
  requestId?: string, runId?: string, commandId?: string, attachmentIds?: string[], reason?: string,
}
// Exactly one of the three representations is present.
export type Message = MessageBase & (
  | { body: string, bodyRef?: never, item?: never }
  | { bodyRef: string, body?: never, item?: never }
  | { item: HarnessItem, body?: never, bodyRef?: never }
)

export type Change = {
  kind: "change", id: string, rev: string, conversationId: string, runId: string,
  base: string, head: string, path: string, patchRef: string,
}

export type Assignment = {
  kind: "assignment", id: string, rev: string, parentRunId: string,
  childConversationId: string, generation: string, state: string,
  childRunId?: string, resultMessageId?: string,
}

export type Receipt = {
  kind: "receipt", id: string, rev: string,
  state: "accepted" | "applied" | "refused" | "withdrawn" | "uncertain" | "settled",
  conversationId?: string, generation?: string, reason?: string, currentRev?: string,
  runId?: string, requestId?: string, messageId?: string, draftId?: string,
  originalCommandId?: string, resolutionCommandId?: string,
  resolution?: "arrived" | "send_again",
  holdReason?: "request_pending" | "delivery_unknown" | "busy" | "input_unavailable",
  blockingRequestId?: string, supersededBy?: string,
}

export type Row = Conversation | Draft | Run | Request | Message | Change | Assignment | Receipt
export type RowKind = Row["kind"]

const ids = array(id, { unique: true })
const base = { id, rev: id }

// Without a source this is the original summary shape. With one, exactly
// one field holds the inspected text, bounded in UTF-8 bytes by the helper.
const requestAction = object({ kind: id, target: id }, {
  command: id, subjectKind: id, source: inspectionSource, omittedBytes: int(0), redacted: bool,
}, (a) => {
  if (has(a, "subjectKind") && (a.kind !== "question" || !has(a, "source"))) return false
  const kind = a.subjectKind ?? a.kind
  if (has(a, "subjectKind") && !subjectKind(kind)) {
    return inspectedText(a.target) && (!has(a, "command") || inspectedText(a.command))
  }
  if (kind === "command" && !has(a, "command")) return false
  if (!has(a, "source")) return !has(a, "omittedBytes") && !has(a, "redacted")
  if (!subjectKind(kind) || (kind !== "command" && has(a, "command"))) return false
  return inspectedText(a.command ?? a.target)
})

const checks: Record<RowKind, Check> = {
  conversation: object({
    kind: oneOf("conversation"), ...base, projectId: id, updatedAt: timestamp,
    title: (v) => typeof v === "string", agent: id, route: oneOf("terminal", "direct"),
    generation: id, availability: oneOf("online", "offline", "ended", "unknown"), actions: ids,
  }, {
    projectName: pattern(/^[^/\\\u0000-\u001f\u007f]{1,255}$/u),
    // A newer helper may send marks this window does not know. That is no
    // mark, never a damaged record (projectMarkOf).
    projectMark: () => true,
    status: harnessStatus, sessionId: id, activeRunId: id, latestMessageId: id,
    readThroughId: id, supersededBy: id,
    history: oneOf("loading", "complete", "partial", "unavailable"), historyReason: id,
  }, (o) =>
    !(o.route === "direct" && has(o, "sessionId")) &&
    has(o, "historyReason") === (o.history === "unavailable")),

  draft: object({ kind: oneOf("draft"), ...base, conversationId: id, text: (v) => typeof v === "string" },
    { replyTo: id, attachmentIds: ids }),

  run: object({
    kind: oneOf("run"), ...base, conversationId: id, generation: id, startedAt: timestamp,
    endedAt: nullable(timestamp),
    phase: oneOf("starting", "running", "waiting", "stopping", "completed", "stopped", "failed", "unknown"),
  }, { causeMessageId: id, reason: id }),

  request: object({
    kind: oneOf("request"), ...base, conversationId: id, generation: id, runId: id, question: id,
    action: requestAction,
    state: oneOf("open", "claimed", "answered", "expired", "cancelled", "uncertain"),
    responseMode: oneOf("live", "message", "terminal"),
  }, {
    choices: array(object({ id, label: id }, { detail: id, acceptsText: bool, role: oneOf("allow", "deny", "other") }), { min: 1 }),
    form: requestForm, unanswerable: id,
    expiresAt: pattern(/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z$/),
    commandId: id,
    outcome: object({ decision: oneOf("allowed", "denied", "answered") }, { choiceId: id }),
  }, requestRules),

  message: object({
    kind: oneOf("message"), ...base, conversationId: id, at: timestamp, position, author: id,
    state: oneOf("queued", "streaming", "complete", "withdrawn", "interrupted", "uncertain"),
  }, {
    body: (v) => typeof v === "string", bodyRef: id, item: harnessItem,
    requestId: id, runId: id, commandId: id, attachmentIds: ids, reason: id,
  }, (o) => {
    if (has(o, "reason") && (o.author !== "user" || o.state !== "withdrawn" || !has(o, "commandId"))) return false
    const forms = ["body", "bodyRef", "item"].filter((k) => has(o, k)).length
    const item = o.item as { kind?: string } | undefined
    const asks = item?.kind === "approval" || item?.kind === "question"
    return forms === 1 && (!asks || has(o, "requestId"))
  }, "extensible"),

  change: object({
    kind: oneOf("change"), ...base, conversationId: id, runId: id, base: id, head: id, path: id, patchRef: id,
  }),

  assignment: object({
    kind: oneOf("assignment"), ...base, parentRunId: id, childConversationId: id, generation: id, state: id,
  }, { childRunId: id, resultMessageId: id }),

  receipt: object({
    kind: oneOf("receipt"), ...base,
    state: oneOf("accepted", "applied", "refused", "withdrawn", "uncertain", "settled"),
  }, {
    conversationId: id, generation: id, reason: id, currentRev: id, runId: id, requestId: id,
    messageId: id, draftId: id, originalCommandId: id, resolutionCommandId: id,
    resolution: oneOf("arrived", "send_again"),
    holdReason: oneOf("request_pending", "delivery_unknown", "busy", "input_unavailable"),
    blockingRequestId: id, supersededBy: id,
  }, receiptRules),
}

function requestRules(o: Record<string, unknown>): boolean {
  const { form, choices, state, outcome, action, responseMode } = o as Request
  if (has(o, "unanswerable") && state !== "open") return false
  if (outcome && state !== "answered") return false
  if (choices) return !form && new Set(choices.map((c) => c.id)).size === choices.length
  if (!form || action.kind !== "question" || action.command || responseMode === "message") return false
  if (outcome && (outcome.decision !== "answered" || outcome.choiceId)) return false
  return responseMode === "terminal" || !form.questions.some((q) => q.secret)
}

function receiptRules(o: Record<string, unknown>): boolean {
  if (has(o, "resolution") !== has(o, "resolutionCommandId")) return false
  if (has(o, "blockingRequestId") && o.holdReason !== "request_pending") return false
  if (o.holdReason === "request_pending" && !has(o, "blockingRequestId")) return false
  if (has(o, "holdReason") && o.state !== "accepted") return false
  if (o.reason === "conversation_merged" && !has(o, "supersededBy")) return false
  if ((o.state === "refused" || o.state === "uncertain") && !has(o, "reason")) return false
  if (o.state === "settled" &&
    !["closed_as_sent", "closed_otherwise", "closed_unknown", "sent_only"].includes(o.reason as string)) return false
  if (o.reason === "sent_only" && (o.state !== "settled" || !has(o, "messageId") || has(o, "requestId"))) return false
  return true
}

const markName = (v: unknown): v is MarkName => (PROJECT_MARKS as readonly unknown[]).includes(v)

// The project's mark and colour, or null when the helper sent none or a name
// this window does not know: then a neutral mark is shown, not a guess.
export function projectMarkOf(c: Conversation): ProjectMark | null {
  const p = c.projectMark
  if (typeof p !== "object" || p === null) return null
  const { mark, tint } = p as { mark?: unknown, tint?: unknown }
  return markName(mark) && markName(tint) ? { mark, tint } : null
}

export const ROW_KINDS = Object.keys(checks) as RowKind[]

export function isRow(v: unknown): v is Row {
  if (typeof v !== "object" || v === null) return false
  const kind = (v as { kind?: unknown }).kind
  const check = typeof kind === "string" && has(checks, kind) ? checks[kind as RowKind] : undefined
  return check !== undefined && check(v)
}

// What can still be said about a record that failed its check: the key, if
// both parts survived, so the old value can be replaced by a placeholder.
export function recoverKey(v: unknown): { kind: string, id: string } | null {
  if (typeof v !== "object" || v === null) return null
  const { kind, id: key } = v as { kind?: unknown, id?: unknown }
  return typeof kind === "string" && kind !== "" && typeof key === "string" && key !== ""
    ? { kind, id: key } : null
}
