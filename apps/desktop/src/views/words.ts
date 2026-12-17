// Plain wording shared by the views. Times come in as RFC 3339 strings and
// are shown in the reader's own clock.

import type { Attention, JobRow, Machine, Question, RunSummary } from "./props";

const clockFmt = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" });
const dayFmt = new Intl.DateTimeFormat(undefined, { weekday: "short", day: "numeric", month: "short" });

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
  finished: "Finished",
  stopped: "Stopped",
  failed: "Failed",
  updated: "Updated",
  ended: "Ended",
  offline: "Offline",
};

/** The short state under a job title. Never colour alone: this text is always there. */
export function stateText(row: JobRow): string {
  if (row.attention === "needs") return row.waiting > 1 ? `${row.waiting} questions need you` : "Needs you";
  if (row.attention === "finished" || row.attention === "updated") return `${attentionWords[row.attention]} ${clock(row.updatedAt)}`;
  return attentionWords[row.attention];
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

/** How a question ended, never guessed from it disappearing. */
export function questionOutcome(q: Question): string | null {
  switch (q.state) {
    case "open":
      return null;
    case "claimed":
      return "Answer on its way";
    case "expired":
      return "Expired before an answer";
    case "cancelled":
      return "Withdrawn by the agent";
    case "uncertain":
      return "Closed";
    case "answered":
      if (!q.outcome) return "Closed";
      if (q.outcome.choiceLabel) return `Answered: ${q.outcome.choiceLabel}`;
      return q.outcome.decision === "allowed" ? "Allowed" : q.outcome.decision === "denied" ? "Not allowed" : "Answered";
  }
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
  return [took ? `${head} ${live ? "for" : "after"} ${took}` : head, steps, files].filter(Boolean).join(", ");
}

export function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}
