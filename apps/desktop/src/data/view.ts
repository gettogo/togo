// What the store publishes and what its selectors return. Everything here is
// read-only: a new snapshot replaces the old one whenever anything changes.

import type {
  Conversation, Message, Outcome, ProjectMark, Receipt, Request, Row, Run,
} from "../seam/records";
import type { Key, Local, State } from "../seam/types";
import type { FilePatch } from "./patch";

export type Unreadable = { kind: "unreadable", key: Key | null }
export type Stored = Row | Unreadable

// How the window's copy relates to the native side's.
//   starting   no copy yet
//   live       following the stream
//   resyncing  a fresh copy is on its way; the old picture is still shown
//   stopped    the helper changed; the known copy stays, offline
//   broken     the bridge failed repeatedly; retry() starts again
export type Sync = "starting" | "live" | "resyncing" | "stopped" | "broken"

export type HelperChange = { knownHostId: string, newHostId: string, encounter: string }

// A body read for a message: by reference, or to repair growth that could
// not be applied.
export type Body =
  | { state: "loading", rev: string }
  | { state: "ready", rev: string, text: string }
  | { state: "failed", rev: string, error: string }

export type History = {
  // The message the pages are counted back from; it is not part of them.
  anchor: string | null
  entries: ReadonlyMap<string, Stored>
  next: string | null
  loading: boolean
  // Being read again after a fresh copy; the entries shown are the old ones
  // until the new pages are in.
  refreshing: boolean
  // True once a page came back without next: nothing older is left to read.
  done: boolean
  error: string | null
}

export type DraftState = {
  saved: Local | null
  // Text typed here and not yet saved; null when there is none.
  unsaved: string | null
  // The revision the unsaved text was typed on; a save compares against it,
  // so a version saved meanwhile elsewhere comes back as a conflict.
  base: string | null
  // Counts edits, so a reply can tell whether typing went on during its save.
  edits: number
  saving: boolean
  // The other version when a save lost to a newer one; unsaved text stays.
  // Once mine is kept beside it on this computer, it carries mine as aside.
  conflict: Local | null
  // Mine is neither text of the stored pair, which this window has not
  // shown: a third text. It stays on screen, unsaved, and nothing is
  // written until the person drops it to see the saved versions.
  third: boolean
  // The aside this window last wrote, to tell its own from another window's.
  asideSent: string | null
  error: string | null
}

export type Snapshot = {
  sync: Sync
  connection: State | null
  stream: string | null
  hostId: string | null
  epoch: string | null
  cursor: string | null
  // Live rows by key, as in rowKey().
  rows: ReadonlyMap<string, Stored>
  // An unreadable entry without a key: something is missing, decisions stay off.
  incomplete: boolean
  bodies: ReadonlyMap<string, Body>
  history: ReadonlyMap<string, History>
  drafts: ReadonlyMap<string, DraftState>
  // Requests last seen before they left the live set, so a closed question
  // can still be shown. Disappearance is never read as an answer.
  gone: ReadonlyMap<string, Request>
  helperChange: HelperChange | null
  // The window is closing: drafts are being saved and cannot be edited.
  closing: boolean
  // Answers sent from this window, by request, until the request's record changes.
  answers: ReadonlyMap<string, AnswerState>
  // False once the helper said it takes no answers from here.
  answering: boolean
  // Changed lines read for the view, by change, until the change's record moves.
  patches: ReadonlyMap<string, PatchState>
}

// reading: asked for. ready: read; file is null when the text held no file
// that can be shown. failed: not read just now; it is asked for again.
export type PatchState =
  | { rev: string, state: "reading" }
  | { rev: string, state: "ready", file: FilePatch | null }
  | { rev: string, state: "failed" }

// sending: on its way. sent: the helper took it. refused: nothing was sent or
// the helper turned it down, with its reason. unknown: it may have arrived;
// it is not sent again for this revision.
export type AnswerState = { rev: string, choiceId?: string, phase: "sending" | "sent" | "refused" | "unknown", reason?: string }

// --- Selector results

export type JobState =
  | "needsYou" | "running" | "waiting" | "completed" | "failed" | "stopped" | "updated" | "offline"

export type Job = {
  conversation: Conversation
  needsYou: boolean
  // Open or in-doubt requests of the current generation.
  requests: Request[]
  activeRun: Run | null
  lastRun: Run | null
  state: JobState
  // Set when the conversation has a draft saved here.
  hasDraft: boolean
}

export type Project = {
  projectId: string
  // projectName when sent, else null; two projects can share a name.
  name: string | null
  // The mark the helper keeps for the project, from its first conversation
  // that carries one; null until then.
  mark: ProjectMark | null
  jobs: Job[]
  needsYou: number
}

export type Text =
  | { state: "ready", text: string }
  | { state: "loading" }
  | { state: "failed", error: string }

export type LineEntry =
  | { kind: "message", message: Message, text: Text | null, live: boolean, receipt?: Receipt }
  | { kind: "request", request: Request }
  | { kind: "run", run: Run }
  | { kind: "unreadable", key: Key | null }

export type Line = {
  conversation: Conversation | null
  entries: LineEntry[]
  // The message the view may treat as the newest; null while history is
  // loading or cut, so the view never presents an early entry as current.
  current: string | null
  history: History | null
  canLoadOlder: boolean
}

export type QuestionView = {
  request: Request
  // open: waiting for a person. closed: answered, expired, cancelled or gone.
  phase: "open" | "uncertain" | "closed"
  // Known only when the record names a decision.
  outcome: Outcome | null
  // True when the request left the live set; the result is then unknown.
  gone: boolean
  // Pending in the conversation's current generation.
  current: boolean
  terminalOnly: boolean
  receipt: Receipt | null
}

export type DraftView = {
  conversationId: string
  text: string
  saved: Local | null
  dirty: boolean
  saving: boolean
  conflict: Local | null
  // Both texts of the conflict are stored: mine is the kept aside.
  kept: boolean
  // Mine is a third text, neither of the stored pair: no choice is offered.
  third: boolean
  error: string | null
}
