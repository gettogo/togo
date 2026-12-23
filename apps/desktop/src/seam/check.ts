// Small shape checks for data that crosses into the window. They follow the
// JSON schemas closely enough to refuse a damaged record, without bringing a
// schema library into the app.

import type { HarnessItemQuestion, HarnessQuestion } from "./harness";

export type Check = (v: unknown) => boolean

const plain = (v: unknown): v is Record<string, unknown> =>
  typeof v === "object" && v !== null && !Array.isArray(v)

// JSON Schema lengths count code points, not UTF-16 units.
const points = (s: string): number => {
  let n = 0
  for (const _ of s) n++
  return n
}

export const str = (max?: number): Check => (v) =>
  typeof v === "string" && (max === undefined || points(v) <= max)
export const id: Check = (v) => typeof v === "string" && v.length > 0
export const idMax = (max: number): Check => (v) => id(v) && points(v as string) <= max
export const bool: Check = (v) => typeof v === "boolean"
export const int = (min = Number.MIN_SAFE_INTEGER, max = Number.MAX_SAFE_INTEGER): Check => (v) =>
  typeof v === "number" && Number.isInteger(v) && v >= min && v <= max
export const num = (min: number, max: number): Check => (v) =>
  typeof v === "number" && Number.isFinite(v) && v >= min && v <= max
export const pattern = (re: RegExp, base: Check = str()): Check => (v) => base(v) && re.test(v as string)
export const oneOf = (...values: readonly unknown[]): Check => (v) => values.includes(v)
export const nullable = (c: Check): Check => (v) => v === null || c(v)

export const array = (c: Check, opts: { unique?: boolean, min?: number, max?: number } = {}): Check => (v) => {
  if (!Array.isArray(v) || !v.every(c)) return false
  if (opts.min !== undefined && v.length < opts.min) return false
  if (opts.max !== undefined && v.length > opts.max) return false
  if (opts.unique && new Set(v.map((x) => JSON.stringify(x))).size !== v.length) return false
  return true
}

export const record = (c: Check, maxProps = Infinity): Check => (v) =>
  plain(v) && Object.keys(v).length <= maxProps && Object.values(v).every(c)

// Objects are closed unless the reader accepts future optional fields.
export const object = (
  required: Record<string, Check>,
  optional: Record<string, Check> = {},
  rule: (o: Record<string, unknown>) => boolean = () => true,
  fields: "closed" | "extensible" = "closed",
): Check => (v) => {
  if (!plain(v)) return false
  for (const [k, c] of Object.entries(required)) if (!Object.hasOwn(v, k) || !c(v[k])) return false
  for (const [k, x] of Object.entries(v)) {
    if (Object.hasOwn(required, k)) continue
    if (Object.hasOwn(optional, k)) {
      if (!optional[k]!(x)) return false
    } else if (fields === "closed") return false
  }
  return rule(v)
}

export const has = (o: Record<string, unknown>, k: string): boolean =>
  Object.prototype.hasOwnProperty.call(o, k)

export const timestamp = pattern(
  /^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$/,
)

const MAX_POSITION = 9223372036854775807n
// Positions are decimal strings up to 2^63 - 1, compared as integers.
export const position: Check = (v) =>
  typeof v === "string" && /^[0-9]{1,19}$/.test(v) && BigInt(v) > 0n && BigInt(v) <= MAX_POSITION

// --- Harness items and status, as carried in message.item and conversation.status.

const state = oneOf("running", "waiting", "ok", "failed", "denied", "cancelled",
  "interrupted", "idle", "pending", "active", "done", "skipped")
const endedAt = nullable(timestamp)
const anchor = object({ epoch: str(), bytes: int(0), line: int(0) }, { needle: str(480) })
const image = object({}, { path: str(), mediaType: str(), bytes: int(0), data: str(65536) })
const images = array(image, { max: 10 })
const text = object({ text: str(65536), partial: bool }, { appendFrom: int(0) })
const subject = object({
  kind: oneOf("command", "file", "url", "text"),
  text: (v) => id(v) && points(v as string) <= 1024 && !/[\u0000-\u0009\u000b-\u001f\u007f-\u009f]/.test(v as string),
})
const choice = object({ id: str(), label: str(200) }, { detail: str() })
export const inspectionSource = oneOf("hook", "dialog", "screen", "missing")
export const subjectKind = oneOf("command", "file", "url", "text")
export const inspectedText: Check = (v) =>
  typeof v === "string" && v.length > 0 && new TextEncoder().encode(v).length <= 16384
const inspection = object({ kind: subjectKind, text: inspectedText, source: inspectionSource },
  { redacted: bool, omittedBytes: int(0) })

const question = object(
  { id: str(), prompt: str(), options: array(choice), multi: bool, allowText: bool },
  { header: str(), required: bool, secret: bool, default: array(str()), when: object({ question: str(), equals: array(str()) }) },
)

// Submitted option IDs and typed answers, including defaults, share the
// helper's byte limit. Reject lone surrogates before encoding replaces them.
export const answerValue = (value: string): boolean =>
  value.length > 0 && !/[\u0000-\u0008\u000b-\u001f\u007f-\u009f\ud800-\udfff]/u.test(value) &&
  new TextEncoder().encode(value).length <= 4096

// Conditions refer to earlier questions by ID. Each default is an option
// ID, except for at most one custom value where text is allowed.
function validForm(fields: HarnessQuestion[]): boolean {
  if (fields.length < 1 || fields.length > 64) return false
  const secret = fields.some((q) => q.secret)
  const seen = new Set<string>()
  for (const q of fields) {
    if (!q.id || seen.has(q.id) || (q.secret && q.options.length) || (secret && q.default)) return false
    const w = q.when
    if (w && (!seen.has(w.question) || !w.equals.length || new Set(w.equals).size !== w.equals.length)) return false
    seen.add(q.id)
    const options = new Set(q.options.map((o) => o.id))
    if (options.has("") || options.size !== q.options.length) return false
    const values = q.default ?? []
    if (!q.multi && values.length > 1 || new Set(values).size !== values.length || !values.every(answerValue)) return false
    if (values.filter((v) => !options.has(v)).length > (q.allowText ? 1 : 0)) return false
  }
  return true
}

export const requestForm = object({ questions: array(question) }, {},
  (form) => validForm(form.questions as HarnessQuestion[]))

const itemQuestion = object({ questions: array(question, { min: 1 }) }, {
  answered: record(array(str())), answeredInWords: array(id, { unique: true }),
  answerable: bool, requestId: str(), inspection,
}, (o) => {
  const item = o as HarnessItemQuestion
  if (!item.questions.some((q) => q.secret)) return true
  // Empty lists can mark closure, but no part of a private answer travels.
  return item.answerable === false && validForm(item.questions) && !item.answeredInWords?.length &&
    Object.values(item.answered ?? {}).every((picks) => picks.length === 0)
})

const bodies: Record<string, Check> = {
  user: object({ text: str(), queued: bool, source: oneOf("phone", "desk", "unknown") },
    { withdrawn: bool, images }),
  assistant: text,
  thinking: text,
  tool: object({
    callId: str(), name: str(), title: str(800),
    category: oneOf("read", "edit", "write", "search", "shell", "web", "agent", "mcp", "other"),
    state, startedAt: timestamp, endedAt,
  }, {
    subject: nullable(subject), output: str(), exitCode: nullable(int()),
    files: array(object({ path: str(), added: int(0), removed: int(0) })), images,
  }),
  turn: object({ state, startedAt: timestamp, endedAt, steps: int(0), filesChanged: int(0) }),
  approval: object({ requestId: pattern(/^r_[a-z2-7]{10}$/) },
    { resolved: oneOf("phone", "desk", "expired", "gone"), owner: str() }),
  question: itemQuestion,
  plan: object({ done: int(0), total: int(0) }, { current: str() }),
  agent: object({ agentId: str(), name: str(), state, startedAt: timestamp, endedAt },
    { role: str(), summary: str() }),
  background: object({
    jobId: str(), kind: oneOf("shell", "server", "exec", "job"), title: str(), state,
    startedAt: timestamp, endedAt,
  }, { command: str() }),
  notice: object({
    level: oneOf("info", "warning", "error"),
    code: oneOf("compacted", "model", "mode", "rate_limit", "error", "resumed",
      "interrupted", "fallback", "continued", "ended"),
    text: str(),
  }, {
    reason: oneOf("auth", "provider_unreachable", "rate_limit", "model_not_found",
      "context_overflow", "crashed", "refused", "other"),
  }),
  shell: object({ command: str(), state, exitCode: nullable(int()), startedAt: timestamp, endedAt },
    { cwd: str(), output: str(4096) }),
}

export const harnessItem: Check = object(
  { id: idMax(128), seq: int(1), kind: oneOf(...Object.keys(bodies)), at: timestamp },
  { turnId: str(), parent: str(), anchor, ...bodies },
  // The body sits under the key named by kind and no other body key is set.
  (o) => Object.keys(bodies).every((k) => has(o, k) === (o.kind === k)),
)

export const harnessStatus: Check = object({}, {
  model: str(), mode: str(), effort: str(),
  contextPercent: num(0, 100), costUsd: num(0, Infinity),
  meters: array(object({ id: str(), label: str(), percent: num(0, 100) }, { resetsAt: timestamp })),
  facts: array(object({ label: str(), value: str() })),
  actions: array(object(
    { id: str(), label: str(), role: oneOf("normal", "primary", "destructive") },
    { confirm: str(), args: record(() => true, 16) },
  )),
})
