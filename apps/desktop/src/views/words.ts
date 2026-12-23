// Plain wording shared by the views. Times come in as RFC 3339 strings and
// are shown in the reader's own clock.

import type { Attention, JobRow, Machine, Question, QuestionState, RunSummary } from "./props";

/** An option can apply beyond this request. Keep its scope beside the label. */
export function choiceWords(choice: Question["choices"][number]): string {
  return choice.detail ? choice.label + " · " + choice.detail : choice.label;
}

const clockFmt = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" });
const dayFmt = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short" });
const weekdayFmt = new Intl.DateTimeFormat(undefined, { weekday: "short" });
const shortDayFmt = new Intl.DateTimeFormat(undefined, { day: "numeric", month: "short" });

export function clock(iso: string | null | undefined, now = Date.now()): string {
  if (!iso) return "";
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return "";
  const sameDay = new Date(t).toDateString() === new Date(now).toDateString();
  return sameDay ? clockFmt.format(t) : `${dayFmt.format(t)}, ${clockFmt.format(t)}`;
}

/** "3 days", "40 min": how long something has been going. */
export function lasting(fromIso: string, toIso: string | null, now = Date.now()): string {
  const from = Date.parse(fromIso);
  const to = toIso ? Date.parse(toIso) : now;
  if (Number.isNaN(from) || Number.isNaN(to)) return "";
  const s = Math.max(0, Math.round((to - from) / 1000));
  if (s < 60) return `${s} s`;
  const m = Math.round(s / 60);
  if (m < 60) return `${m} min`;
  const h = Math.round(m / 60);
  if (h < 48) return h === 1 ? "1 hour" : `${h} hours`;
  return `${Math.round(h / 24)} days`;
}

const attentionWords: Record<Attention, string> = {
  needs: "Needs you",
  working: "Working",
  waiting: "Waiting",
  finished: "Finished",
  stopped: "Stopped",
  failed: "Failed",
  updated: "Updated",
  ended: "Ended",
  offline: "Offline",
};

/** The short state under a job title. Never colour alone: this text is always there. */
export function stateText(row: JobRow): string {
  if (row.attention === "needs") {
    // Needs a person, yet nothing open: an earlier answer is in doubt.
    if (row.waiting === 0) return QUESTION.uncertain.status;
    return row.waiting > 1 ? `${row.waiting} questions need you` : QUESTION.open.status;
  }
  if (row.attention === "finished" || row.attention === "updated") return `${attentionWords[row.attention]} ${clock(row.updatedAt)}`;
  return attentionWords[row.attention];
}

/** The short state in a row's second line: the state word alone, the time stands beside it. */
export function rowState(row: JobRow): string {
  if (row.attention === "needs") return stateText(row);
  return attentionWords[row.attention];
}

/** "now", "4m", "3h", "Tue": how long ago, short enough for a row's time column. */
export function ago(iso: string | null | undefined, now = Date.now()): string {
  if (!iso) return "";
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return "";
  const m = Math.floor(Math.max(0, now - t) / 60_000);
  if (m < 1) return "now";
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 24) return `${h}h`;
  const d = Math.floor(h / 24);
  return d < 7 ? weekdayFmt.format(t) : shortDayFmt.format(t);
}

/** "6 min ago", "2 hours ago", "yesterday": for the line that names who speaks. */
export function agoLong(iso: string | null | undefined, now = Date.now()): string {
  if (!iso) return "";
  const t = Date.parse(iso);
  if (Number.isNaN(t)) return "";
  const m = Math.floor(Math.max(0, now - t) / 60_000);
  if (m < 1) return "just now";
  if (m < 60) return `${m} min ago`;
  const h = Math.floor(m / 60);
  if (h < 24) return h === 1 ? "1 hour ago" : `${h} hours ago`;
  return clock(iso, now);
}

export function machineText(m: Machine, now = Date.now()): string {
  const at = m.verifiedAt ? clock(m.verifiedAt, now) : null;
  switch (m.phase) {
    case "connecting":
      return "Connecting";
    case "following":
      return "Connected";
    case "refreshing":
      return "Refreshing";
    case "offline":
      return at ? `Offline, as of ${at}` : "Offline, never verified";
    case "unsupported":
      return "Helper needs an update";
  }
}

interface QuestionWords {
  /** The short state, the same in the list, on the line and on the question. */
  readonly status: string;
  /** What the reader can do about it, while the request is still pending. */
  readonly how: string | null;
  /** Still pending for the agent: open, claimed or in doubt. */
  readonly pending: boolean;
  /** A person has to look: open, or an earlier answer in doubt. */
  readonly needsYou: boolean;
}

// One place for the words of each request state. The helper keeps open,
// claimed and uncertain requests pending; the others say only what the
// record holds, never why it closed.
const QUESTION: Record<QuestionState, QuestionWords> = {
  open: { status: "Needs you", how: "Answer in the terminal. This preview shows the question but does not answer it.", pending: true, needsYou: true },
  claimed: { status: "Answer on its way", how: "An answer is on its way to the agent.", pending: true, needsYou: false },
  uncertain: { status: "Answer not confirmed", how: "An earlier answer may have reached the agent. The terminal shows whether it did.", pending: true, needsYou: true },
  answered: { status: "Answered", how: null, pending: false, needsYou: false },
  expired: { status: "Expired", how: null, pending: false, needsYou: false },
  cancelled: { status: "Cancelled", how: null, pending: false, needsYou: false },
  gone: { status: "Closed", how: null, pending: false, needsYou: false },
  old: { status: "No longer current", how: null, pending: false, needsYou: false },
};

export const questionWords = (state: QuestionState): QuestionWords => QUESTION[state];

/** The short state of one request, with the recorded answer when there is one. */
export function questionStatus(q: Question): string {
  if (q.state === "answered" && q.outcome) {
    if (q.outcome.choiceLabel) return `Answered: ${q.outcome.choiceLabel}`;
    if (q.outcome.decision === "allowed") return "Allowed";
    if (q.outcome.decision === "denied") return "Not allowed";
  }
  return QUESTION[q.state].status;
}

const NOT_SENT: Record<string, string> = {
  offline: "Not sent. The helper is not reachable.",
  inactive: "Not sent. The window was not in front.",
  busy: "Not sent. Another answer is being sent.",
  not_sent: "Not sent. Try again, or answer in the terminal.",
  already_claimed: "Already answered elsewhere.",
  answered_elsewhere: "Already answered elsewhere.",
  unsupported: "This helper takes answers in the terminal only.",
};

/** What became of an answer given from this window. */
export function givenWords(q: Question): string {
  const g = q.given;
  if (!g) return "";
  if (g.phase === "sending") return "Sending your answer";
  if (g.phase === "sent") return QUESTION.claimed.status;
  if (g.phase === "unknown") return `Your answer may have reached the agent. The terminal on ${q.machine} shows whether it did.`;
  return NOT_SENT[g.reason ?? ""] ?? "Not sent. The question changed.";
}

/** The words under a question on the line. */
export function questionLine(q: Question): string {
  return q.state === "open" ? "Needs you · answer in the terminal" : questionStatus(q);
}

export function runText(r: RunSummary): string {
  const steps = r.steps != null ? `${r.steps} ${r.steps === 1 ? "step" : "steps"}` : null;
  const files = r.filesChanged ? `${r.filesChanged} ${r.filesChanged === 1 ? "file" : "files"} changed` : null;
  const took = lasting(r.startedAt, r.endedAt);
  const head =
    r.phase === "completed" ? "Finished" :
    r.phase === "failed" ? "Failed" :
    r.phase === "stopped" ? "Stopped" :
    r.phase === "running" || r.phase === "starting" ? "Working" :
    r.phase === "waiting" ? "Waiting" :
    r.phase === "stopping" ? "Stopping" : "Ended";
  const live = r.endedAt === null;
  // An end with no recorded outcome claims neither success nor failure.
  const unconfirmed = r.phase === "unknown" ? "outcome not recorded" : null;
  return [took ? `${head} ${live ? "for" : "after"} ${took}` : head, unconfirmed, steps, files].filter(Boolean).join(", ");
}

export function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}
