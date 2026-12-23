// Protocol 1 harness types that workspace records carry unchanged:
// a message's item and a conversation's status. Mirrors protocol/v1/schema.json.

export type Timestamp = string

export type HarnessItemState =
  | "running" | "waiting" | "ok" | "failed" | "denied" | "cancelled"
  | "interrupted" | "idle" | "pending" | "active" | "done" | "skipped"

export type HarnessKind =
  | "user" | "assistant" | "thinking" | "tool" | "turn" | "approval"
  | "question" | "plan" | "agent" | "background" | "notice" | "shell"

export type HarnessAnchor = { epoch: string, bytes: number, line: number, needle?: string }
export type HarnessImage = { path?: string, mediaType?: string, bytes?: number, data?: string }
export type HarnessText = { text: string, partial: boolean, appendFrom?: number }
export type HarnessFileChange = { path: string, added: number, removed: number }
export type Subject = { kind: "command" | "file" | "url" | "text", text: string }

export type HarnessItemUser = {
  text: string, queued: boolean, withdrawn?: boolean,
  source: "phone" | "desk" | "unknown", images?: HarnessImage[],
}
export type HarnessItemTool = {
  callId: string, name: string, title: string,
  category: "read" | "edit" | "write" | "search" | "shell" | "web" | "agent" | "mcp" | "other",
  subject?: Subject | null, state: HarnessItemState,
  startedAt: Timestamp, endedAt: Timestamp | null,
  output?: string, exitCode?: number | null,
  files?: HarnessFileChange[], images?: HarnessImage[],
  // Where a shell call runs and what it sets, when it names either.
  cwd?: string, env?: { name: string, value: string }[], placeCut?: boolean,
}
export type HarnessItemTurn = {
  state: HarnessItemState, startedAt: Timestamp, endedAt: Timestamp | null,
  steps: number, filesChanged: number,
}
export type HarnessItemApproval = {
  requestId: string, resolved?: "phone" | "desk" | "expired" | "gone", owner?: string,
}
export type HarnessChoice = { id: string, label: string, detail?: string }
export type HarnessQuestion = {
  id: string, header?: string, prompt: string, options: HarnessChoice[],
  multi: boolean, allowText: boolean, required?: boolean, default?: string[],
  when?: { question: string, equals: string[] },
}
export type Inspection = {
  kind: "command" | "file" | "url" | "text", text: string,
  source: "hook" | "dialog" | "screen" | "missing", omittedBytes?: number, redacted?: boolean,
  // More is missing than omittedBytes counts: words, not a number.
  omittedUnknown?: boolean,
} & CallPlace
// Where a command runs and what it sets, sent with callplace.v1.
export type CallPlace = {
  cwd?: string, env?: { name: string, value: string }[], placeCut?: boolean, placeRedacted?: boolean,
}
export type HarnessItemQuestion = {
  inspection?: Inspection,
  questions: HarnessQuestion[], answered?: Record<string, string[]>,
  answerable?: boolean, requestId?: string,
}
export type HarnessItemPlan = { done: number, total: number, current?: string }
export type HarnessItemAgent = {
  agentId: string, name: string, role?: string, state: HarnessItemState,
  startedAt: Timestamp, endedAt: Timestamp | null, summary?: string,
}
export type HarnessItemBackground = {
  jobId: string, kind: "shell" | "server" | "exec" | "job", title: string, command?: string,
  state: HarnessItemState, startedAt: Timestamp, endedAt: Timestamp | null,
}
export type HarnessItemNotice = {
  level: "info" | "warning" | "error",
  code: "compacted" | "model" | "mode" | "rate_limit" | "error" | "resumed"
    | "interrupted" | "fallback" | "continued" | "ended",
  reason?: "auth" | "provider_unreachable" | "rate_limit" | "model_not_found"
    | "context_overflow" | "crashed" | "refused" | "other",
  text: string,
}
export type HarnessItemShell = {
  command: string, cwd?: string, state: HarnessItemState, exitCode: number | null,
  startedAt: Timestamp, endedAt: Timestamp | null, output?: string,
}

type ItemBase = {
  id: string, seq: number, turnId?: string, parent?: string, at: Timestamp, anchor?: HarnessAnchor,
}
// The body sits under the key named by kind; the others are absent.
export type HarnessItem = ItemBase & (
  | { kind: "user", user: HarnessItemUser }
  | { kind: "assistant", assistant: HarnessText }
  | { kind: "thinking", thinking: HarnessText }
  | { kind: "tool", tool: HarnessItemTool }
  | { kind: "turn", turn: HarnessItemTurn }
  | { kind: "approval", approval: HarnessItemApproval }
  | { kind: "question", question: HarnessItemQuestion }
  | { kind: "plan", plan: HarnessItemPlan }
  | { kind: "agent", agent: HarnessItemAgent }
  | { kind: "background", background: HarnessItemBackground }
  | { kind: "notice", notice: HarnessItemNotice }
  | { kind: "shell", shell: HarnessItemShell }
)

export type HarnessMeter = { id: string, label: string, percent: number, resetsAt?: Timestamp }
export type HarnessFact = { label: string, value: string }
export type HarnessActionRef = {
  id: string, label: string, role: "normal" | "primary" | "destructive",
  confirm?: string, args?: Record<string, unknown>,
}
export type HarnessStatus = {
  model?: string, mode?: string, effort?: string, contextPercent?: number, costUsd?: number,
  meters?: HarnessMeter[], facts?: HarnessFact[], actions?: HarnessActionRef[],
}
