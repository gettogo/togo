// The boundary between the native side and a window of the desktop app.
// The native side owns the helper connection, the verified copy, repairs
// and local files; a window gets copies, batches and replies, and asks.
// Every text in here is data from a terminal: it is shown, never run.

import type { Receipt, Row } from "./records";

export type Key = { kind: string, id: string }
// aside: the text that lost a conflict, kept beside the saved one until a
// choice; at most 64 KiB of UTF-8, and an empty string is a real text.
export type Local = { conversationId: string, rev: string, text: string, aside?: string }
export type Entry = Row | { kind: "unreadable", key: Key | null }
export type State = { phase: "connecting" | "following" | "offline" | "refreshing" | "unsupported",
               machine: string, verifiedAt: string | null }
export type Grow = { key: Key, rev: string, from: number, text: string }
export type Part = { part: number, last: boolean, entries: Entry[], drafts: Local[] }
export type Event = { stream: string, seq: number } & (
  | ({ type: "copy", hostId: string, epoch: string, cursor: string, state: State } & Part)
  | ({ type: "batch", cursor: string, remove: Key[], grow: Grow[] } & Part)
  | { type: "reset", reason: "lag" | "refresh" | "scope" | "epoch" }
  | { type: "connection", state: State }
  | { type: "helperChange", knownHostId: string, newHostId: string, encounter: string }
)

export type Bound = { stream: string }
export type FormAnswer = { questionId: string, optionIds?: string[], text?: string }
export type Answer =
  | { choiceId: string, text?: string, answers?: never }
  | { answers: FormAnswer[], choiceId?: never, text?: never }

export type Ask =
  | { op: "subscribe" }                                      // channel supplied separately
  | (Bound & { op: "ack", seq: number })
  | (Bound & { op: "older", conversationId: string, before: string, page?: string })
  | (Bound & { op: "body", messageId: string, rev: string })
  // A change's lines as git prints them, at the revision shown; the reply is a body.
  | (Bound & { op: "patch", changeId: string, rev: string })
  | (Bound & { op: "draft", conversationId: string, base: string | null, text: string, aside?: string })
  // The page sends one answer with the revision it showed. The native side
  // takes the target from its own copy and makes the command.
  | (Bound & { op: "answer", requestId: string, requestRev: string } & Answer)
export type Reply = { stream: string } & ( { ok: true }
  | { items: Entry[], next?: string } | { body: string, rev: string } | { saved: Local }
  | { error: "offline" | "stale" | "limit" | "storage" | "busy" }
  // An answer: the helper's receipt, or why nothing was written (offline,
  // stale, busy, inactive, closed, unsupported). "unknown" alone means the
  // answer was written and no reply came; it is never sent again.
  | { receipt: Receipt } | { error: "inactive" | "closed" | "unsupported" | "unknown" }
  | { error: "conflict", current: Local } )
