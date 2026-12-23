// Plain props for the window's views. The data side turns verified records
// into these shapes; views never see a raw record, a socket or a path they
// could act on. Every string here is terminal text: shown, never run.

import type { Choice, ProjectMark, Request } from "../seam/records";
import type { HarnessQuestion } from "../seam/harness";
import type { State } from "../seam/types";

export type { ProjectMark };

export type Phase = State["phase"];

/** What a job needs from a person, in the order the index explains it. */
export type Attention = "needs" | "working" | "waiting" | "finished" | "stopped" | "failed" | "updated" | "ended" | "offline";

export interface JobRow {
  readonly id: string;
  readonly title: string;
  readonly agent: string;
  readonly attention: Attention;
  /** One plain line: what it is doing or how it ended. */
  readonly line: string;
  /** RFC 3339; the time behind "Updated" or "Finished". */
  readonly updatedAt: string;
  /** Open questions on this job; one entry per request. */
  readonly waiting: number;
  readonly unreadable?: false;
}

export interface UnreadableRow {
  readonly id: string;
  readonly unreadable: true;
}

export type IndexRow = JobRow | UnreadableRow;

export interface ProjectGroup {
  readonly id: string;
  /** Null until the helper supplies a trusted name. */
  readonly name: string | null;
  /** As the helper sent it; null shows the neutral mark. */
  readonly mark: ProjectMark | null;
  readonly rows: readonly IndexRow[];
}

export interface Machine {
  readonly name: string;
  readonly phase: Phase;
  /** When the copy on screen was last confirmed by the helper. */
  readonly verifiedAt: string | null;
  /** Set when a different helper answered on the same machine. */
  readonly helperChange?: { readonly knownHostId: string; readonly newHostId: string };
}

export type History = "loading" | "complete" | "partial" | "unavailable";

export interface ConversationHead {
  readonly id: string;
  readonly title: string;
  readonly agent: string;
  readonly projectName: string | null;
  readonly projectMark: ProjectMark | null;
  readonly availability: "online" | "offline" | "ended" | "unknown";
  readonly history: History | null;
  readonly historyReason?: string;
  /** True while an older page could still be asked for. */
  readonly hasOlder: boolean;
  /** True while that older page is on its way. */
  readonly loadingOlder: boolean;
}

export type MessageState = "queued" | "streaming" | "complete" | "withdrawn" | "interrupted" | "uncertain";

export type ToolState = "running" | "waiting" | "ok" | "failed" | "denied" | "cancelled" | "interrupted" | "other";

/** One stop on the line. `id` is the message ID and the reading anchor. */
export type LineItem =
  | { readonly kind: "prompt"; readonly id: string; readonly rev: string; readonly text: string; readonly at: string; readonly state: MessageState; readonly reason?: string; readonly pending?: boolean; readonly failed?: boolean }
  | { readonly kind: "text"; readonly id: string; readonly rev: string; readonly text: string; readonly by: string; readonly at: string; readonly state: MessageState; readonly pending?: boolean; readonly failed?: boolean }
  | { readonly kind: "work"; readonly id: string; readonly rev: string; readonly work: Work; readonly runId?: string }
  | { readonly kind: "question"; readonly id: string; readonly rev: string; readonly requestId: string }
  | { readonly kind: "result"; readonly id: string; readonly rev: string; readonly run: RunSummary }
  | { readonly kind: "notice"; readonly id: string; readonly rev: string; readonly level: "info" | "warning" | "error"; readonly text: string }
  | { readonly kind: "unreadable"; readonly id: string };

export interface Work {
  readonly id: string;
  /** Short summary shown on the line, e.g. "Read 6 files". */
  readonly title: string;
  readonly category: "read" | "edit" | "write" | "search" | "shell" | "web" | "agent" | "other";
  readonly state: ToolState;
  /** The recorded input, e.g. the command or the files. */
  readonly input: string | null;
  /** What the record says the input is; only "command" is shown as one. */
  readonly inputKind: "command" | "file" | "url" | "text" | null;
  /** Tail of the recorded output; at most a few KiB. */
  readonly output: string | null;
  readonly exitCode: number | null;
  readonly startedAt: string;
  readonly endedAt: string | null;
  readonly files: readonly { readonly path: string; readonly add: number; readonly del: number }[];
}

export interface RunSummary {
  readonly id: string;
  readonly phase: "starting" | "running" | "waiting" | "stopping" | "completed" | "stopped" | "failed" | "unknown";
  readonly startedAt: string;
  readonly endedAt: string | null;
  readonly steps: number | null;
  readonly filesChanged: number | null;
  readonly reason?: string;
}

/** One question of a form, read only. */
export interface FormField {
  readonly id: string;
  readonly header?: string;
  readonly prompt: string;
  readonly options: readonly string[];
  readonly allowText: boolean;
  readonly multi: boolean;
}

/**
 * The record's request state, plus two the window works out: "gone" left the
 * live set with nothing recorded after, "old" is still pending in a record
 * that is no longer the conversation's current generation.
 */
export type QuestionState = "open" | "claimed" | "answered" | "expired" | "cancelled" | "uncertain" | "gone" | "old";

export interface Question {
  readonly agentId?: string;
  readonly fields?: HarnessQuestion[];
  readonly recorded?: readonly string[];
  readonly unanswerable?: string;
  readonly generation?: string;
  readonly id: string;
  readonly rev: string;
  readonly conversationId: string;
  /** The run that asked; a step answers to the question only within it. */
  readonly runId: string;
  readonly question: string;
  readonly agent: string;
  readonly projectName: string | null;
  readonly machine: string;
  readonly action: Request["action"];
  readonly choices: readonly Choice[];
  /** The questions of a form, as the conversation recorded them; present only for a form of several. */
  readonly form?: readonly FormField[];
  readonly responseMode: "live" | "message" | "terminal";
  readonly state: QuestionState;
  /** Present only when the helper recorded how it ended. */
  readonly outcome?: { readonly decision: "allowed" | "denied" | "answered"; readonly choiceLabel?: string };
  readonly expiresAt?: string;
  /** The choices this window may send now, by id; absent while it cannot answer. */
  readonly answerable?: readonly string[];
  /** An answer given from this window, until the record changes. */
  readonly given?: { readonly choiceId?: string; readonly phase: "sending" | "sent" | "refused" | "unknown"; readonly reason?: string };
}

export interface Draft {
  readonly conversationId: string;
  readonly text: string;
  /** Null when nothing has been saved for this conversation. */
  readonly rev: string | null;
  readonly status: "saved" | "saving" | "unsaved" | "failed";
  /** This text is neither of two other saved versions; it is not saved and offers no choice. */
  readonly third?: boolean;
}

/** Another window saved a different text on top of ours. */
export interface DraftConflict {
  readonly mine: string;
  readonly theirs: { readonly rev: string; readonly text: string };
  /** Both texts are stored on this computer. */
  readonly kept: boolean;
}

/** Split shows the list of jobs beside the conversation; Focus hides it. */
export type Layout = "split" | "focus";
