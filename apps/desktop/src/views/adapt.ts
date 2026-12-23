// From the data side's selector results (src/data/view.ts) to the plain
// props the views take. Only wording and shape happen here; every decision
// about what is open, waiting or gone was made by the selectors.

import { choiceWords } from "./words";
import type { DraftView, Job, JobState, Line, LineEntry, Project, QuestionView, Snapshot } from "../data/view";
import { projectMarkOf, type HarnessItem, type Message, type Receipt, type Run } from "../seam/records";
import type { Attention, ConversationHead, Draft, DraftConflict, FormField, IndexRow, LineItem, Machine, ProjectGroup, Question, RunSummary, ToolState, Work } from "./props";

const attention: Record<JobState, Attention> = {
  needsYou: "needs",
  running: "working",
  waiting: "waiting",
  completed: "finished",
  failed: "failed",
  stopped: "stopped",
  updated: "updated",
  offline: "offline",
};

function jobLine(j: Job): string {
  if (j.needsYou) return (j.requests.find((r) => r.state === "open") ?? j.requests[0])?.question ?? "";
  if (j.activeRun) return j.activeRun.phase === "waiting" ? "Waiting" : "Working";
  return "";
}

export function toGroups(projects: readonly Project[], unreadable = 0): ProjectGroup[] {
  const groups: ProjectGroup[] = projects.map((p) => ({
    id: p.projectId,
    name: p.name,
    mark: p.mark,
    rows: p.jobs.map((j): IndexRow => ({
      id: j.conversation.id,
      title: j.conversation.title,
      agent: agentName(j.conversation.agent),
      attention: attention[j.state],
      line: jobLine(j),
      updatedAt: j.lastRun?.endedAt ?? j.conversation.updatedAt,
      waiting: j.requests.filter((r) => r.state === "open").length,
    })),
  }));
  if (unreadable > 0) {
    groups.push({ id: "unreadable", name: "Not readable", mark: null, rows: Array.from({ length: unreadable }, (_, i) => ({ id: `unreadable-${i}`, unreadable: true as const })) });
  }
  return groups;
}

// Agents arrive as their command names; the window says their product names.
const AGENTS: Record<string, string> = { opencode: "OpenCode", omp: "OMP", pi: "Pi", claude: "Claude Code", codex: "Codex" };
export const agentName = (a: string): string => AGENTS[a] ?? a;

export function toMachine(s: Pick<Snapshot, "connection" | "helperChange" | "sync">, fallbackName = "This machine"): Machine {
  const c = s.connection;
  const phase = s.sync === "stopped" ? "offline" : s.sync === "resyncing" && c?.phase === "following" ? "refreshing" : c?.phase ?? "connecting";
  return {
    // The helper names the machine; before the first copy the name is empty.
    name: c?.machine || fallbackName,
    phase,
    verifiedAt: c?.verifiedAt ?? null,
    ...(s.helperChange ? { helperChange: { knownHostId: s.helperChange.knownHostId, newHostId: s.helperChange.newHostId } } : {}),
  };
}

export function toQuestion(v: QuestionView, machine: string): Question {
  const r = v.request;
  const taken = v.outcome?.choiceId ? r.choices?.find((c) => c.id === v.outcome!.choiceId) : undefined;
  const label = taken && choiceWords(taken);
  // Gone from the live set: how it ended is unknown. Pending in a record that
  // is no longer current: not what is asked now.
  const pending = r.state === "open" || r.state === "claimed" || r.state === "uncertain";
  const state = v.gone ? "gone" : pending && !v.current ? "old" : r.state;
  return {
    id: r.id,
    rev: r.rev,
    conversationId: r.conversationId,
    runId: r.runId,
    question: r.question,
    agent: "",
    projectName: null,
    machine,
    action: r.action,
    choices: r.choices ?? [],
    generation: r.generation,
    ...(r.form ? { fields: r.form.questions } : {}),
    responseMode: r.responseMode,
    ...(r.unanswerable ? { unanswerable: r.unanswerable } : {}),
    state,
    ...(v.outcome ? { outcome: { decision: v.outcome.decision, ...(label ? { choiceLabel: label } : {}) } } : {}),
    ...(r.expiresAt ? { expiresAt: r.expiresAt } : {}),
  };
}

export function toRun(r: Run): RunSummary {
  return { id: r.id, phase: r.phase, startedAt: r.startedAt, endedAt: r.endedAt, steps: null, filesChanged: null, ...(r.reason ? { reason: r.reason } : {}) };
}

const toolState = (s: string): ToolState =>
  s === "running" || s === "waiting" || s === "ok" || s === "failed" || s === "denied" || s === "cancelled" || s === "interrupted" ? s : s === "done" ? "ok" : "other";

function work(m: Message, item: HarnessItem): Work | null {
  if (item.kind === "tool") {
    const t = item.tool;
    return {
      id: m.id, title: t.title || t.name, category: t.category === "mcp" ? "other" : t.category, state: toolState(t.state),
      input: t.subject?.text ?? null, inputKind: t.subject?.kind ?? null, output: t.output ?? null, exitCode: t.exitCode ?? null,
      startedAt: t.startedAt, endedAt: t.endedAt,
      files: (t.files ?? []).map((f) => ({ path: f.path, add: f.added, del: f.removed })),
    };
  }
  if (item.kind === "shell") {
    const s = item.shell;
    return {
      id: m.id, title: `Ran ${s.command.split(/\s+/)[0] ?? "a command"}`, category: "shell", state: toolState(s.state),
      input: s.command, inputKind: "command", output: s.output ?? null, exitCode: s.exitCode, startedAt: s.startedAt, endedAt: s.endedAt, files: [],
    };
  }
  return null;
}

// A turn's state as the helper reads it into a run: anything it does not
// name has no confirmed outcome.
function turnPhase(state: string): Pick<RunSummary, "phase" | "reason"> {
  switch (state) {
    case "running": return { phase: "running" };
    case "waiting": return { phase: "waiting" };
    case "ok": case "done": case "idle": return { phase: "completed" };
    case "failed": return { phase: "failed" };
    case "denied": return { phase: "failed", reason: state };
    case "cancelled": case "interrupted": return { phase: "stopped", reason: state };
    default: return { phase: "unknown" };
  }
}

// A final explanation travels with the message on a fresh copy. A hold
// lasts only as long as the live receipt says it does.
function promptReason(m: Message, r?: Receipt): string | undefined {
  if (m.state === "withdrawn") {
    const reason = m.reason ?? (r?.state === "withdrawn" ? r.reason : undefined);
    switch (reason) {
      case "not_sent": return "The prompt was not sent.";
      case "generation_changed": return "The session changed before the prompt could be sent.";
      case "offline": return "The agent went offline.";
      case "restored": return "The prompt could not be restored.";
      case "busy": return "The agent was busy.";
      case "request_pending": return "The agent was waiting for an answer.";
      case "run_ended": return "The run ended.";
      default: return reason;
    }
  }
  if (m.state === "uncertain" && r?.state === "uncertain") {
    if (r.reason === "possible_duplicate") return "The agent may have received this prompt twice.";
    if (r.reason === "delivery_unknown") return "Check the conversation before sending again.";
    return r.reason;
  }
  if (m.state !== "queued" || r?.state !== "accepted") return;
  switch (r.holdReason) {
    case "request_pending": return "Waiting for an answer to a question.";
    case "delivery_unknown": return "Delivery of an earlier prompt is unconfirmed.";
    case "busy": return "Waiting for the agent to finish.";
    case "input_unavailable": return "Waiting for the terminal input to be ready.";
  }
  return r.reason === "awaiting_agent" ? "Waiting for the agent to confirm delivery." : r.reason;
}

/** One line item per entry; a request named by a message keeps a single stop. */
export function toItems(entries: readonly LineEntry[], agent = ""): LineItem[] {
  // "agent" and the job's own agent are the voice of the page; others get named.
  const who = (a: string) => (a === "agent" || a === agent ? "" : agentName(a));
  const out: LineItem[] = [];
  const asked = new Set<string>();
  for (const e of entries) {
    if (e.kind === "unreadable") { out.push({ kind: "unreadable", id: `u-${out.length}` }); continue; }
    if (e.kind === "request") {
      if (!asked.has(e.request.id)) { asked.add(e.request.id); out.push({ kind: "question", id: `q-${e.request.id}`, rev: e.request.rev, requestId: e.request.id }); }
      continue;
    }
    // A run still going is the dotted end of the line, not a result.
    if (e.kind === "run") { if (e.run.endedAt) out.push({ kind: "result", id: `r-${e.run.id}`, rev: e.run.rev, run: toRun(e.run) }); continue; }
    const m = e.message;
    const base = { id: m.id, rev: m.rev };
    if (m.requestId) {
      if (!asked.has(m.requestId)) { asked.add(m.requestId); out.push({ kind: "question", ...base, requestId: m.requestId }); }
      continue;
    }
    const item = m.item;
    if (item?.kind === "user" || (!item && m.author === "user")) {
      const text = item ? item.user.text : e.text?.state === "ready" ? e.text.text : "";
      const reason = promptReason(m, e.receipt);
      out.push({ kind: "prompt", ...base, text, at: m.at, state: item?.user.queued && m.state === "complete" ? "queued" : m.state,
        ...(reason ? { reason } : {}), ...(e.text?.state === "loading" ? { pending: true } : {}), ...(e.text?.state === "failed" ? { failed: true } : {}) });
      continue;
    }
    if (!item) {
      const text = e.text?.state === "ready" ? e.text.text : "";
      const pending = e.text?.state === "loading";
      // A body that could not be read is said so, never shown as empty text.
      const failed = e.text?.state === "failed";
      out.push({ kind: "text", ...base, text, by: who(m.author), at: m.at, state: m.state, ...(pending ? { pending } : {}), ...(failed ? { failed } : {}) });
      continue;
    }
    switch (item.kind) {
      case "assistant": out.push({ kind: "text", ...base, text: e.text?.state === "ready" ? e.text.text : item.assistant.text, by: who(m.author), at: m.at, state: m.state,
        ...(e.text?.state === "loading" ? { pending: true } : {}), ...(e.text?.state === "failed" ? { failed: true } : {}) }); break;
      case "tool":
      case "shell": { const w = work(m, item); if (w) out.push({ kind: "work", ...base, work: w, ...(m.runId ? { runId: m.runId } : {}) }); break; }
      case "turn":
        out.push({ kind: "result", ...base, run: { id: m.id, ...turnPhase(item.turn.state), startedAt: item.turn.startedAt, endedAt: item.turn.endedAt, steps: item.turn.steps, filesChanged: item.turn.filesChanged } });
        break;
      case "notice": out.push({ kind: "notice", ...base, level: item.notice.level, text: item.notice.text }); break;
      case "plan": out.push({ kind: "notice", ...base, level: "info", text: `Plan: ${item.plan.done} of ${item.plan.total} done${item.plan.current ? `, now ${item.plan.current}` : ""}` }); break;
      case "agent": out.push({ kind: "notice", ...base, level: "info", text: `${item.agent.name}${item.agent.summary ? `: ${item.agent.summary}` : ""}` }); break;
      case "background": out.push({ kind: "notice", ...base, level: "info", text: `In the background: ${item.background.title}` }); break;
      case "approval": case "question": {
        const rid = item.kind === "approval" ? item.approval.requestId : item.question.requestId;
        if (rid && !asked.has(rid)) { asked.add(rid); out.push({ kind: "question", ...base, requestId: rid }); }
        break;
      }
      case "thinking": break;
    }
  }
  return out;
}

export function toHead(line: Line): ConversationHead | null {
  const c = line.conversation;
  if (!c) return null;
  return {
    id: c.id, title: c.title, agent: agentName(c.agent), projectName: c.projectName ?? null,
    projectMark: projectMarkOf(c), availability: c.availability,
    history: line.history?.loading ? "loading" : c.history ?? null,
    ...(c.historyReason ? { historyReason: c.historyReason } : {}),
    hasOlder: line.canLoadOlder, loadingOlder: line.history?.loading ?? false,
  };
}

export function toDraft(v: DraftView): { draft: Draft; conflict: DraftConflict | null } {
  const status: Draft["status"] = v.error ? "failed" : v.saving ? "saving" : v.dirty ? "unsaved" : "saved";
  return {
    draft: { conversationId: v.conversationId, text: v.text, rev: v.saved?.rev ?? null, status, ...(v.third ? { third: true } : {}) },
    conflict: v.conflict ? { mine: v.text, theirs: { rev: v.conflict.rev, text: v.conflict.text }, kept: v.kept } : null,
  };
}

/**
 * The forms the conversation recorded, by request: a question item with
 * several questions. The request itself may carry only the first one.
 */
export function formsOf(entries: readonly LineEntry[]): Map<string, FormField[]> {
  const out = new Map<string, FormField[]>();
  for (const e of entries) {
    if (e.kind !== "message") continue;
    const item = e.message.item;
    if (item?.kind !== "question" || item.question.questions.length < 2) continue;
    const id = e.message.requestId ?? item.question.requestId;
    if (!id) continue;
    out.set(id, item.question.questions.map((q) => ({
      id: q.id, ...(q.header ? { header: q.header } : {}), prompt: q.prompt,
      options: q.options.map((o) => o.label), allowText: q.allowText, multi: q.multi,
    })));
  }
  return out;
}

// Describe only the picks the record names. Typed values never come back
// through the workspace, and a closure alone proves no particular answer.
export function recordedAnswers(entries: readonly LineEntry[]): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const e of entries) {
    if (e.kind !== "message" || e.message.item?.kind !== "question") continue;
    const body = e.message.item.question;
    const id = e.message.requestId ?? body.requestId;
    if (!id || body.questions.some((q) => q.secret)) continue;
    const lines: string[] = [];
    for (const q of body.questions) {
      const picks = body.answered && Object.hasOwn(body.answered, q.id) ? body.answered[q.id] : undefined;
      const words = q.options.filter((o) => picks?.includes(o.id)).map((o) => o.label);
      if (body.answeredInWords?.includes(q.id)) words.push("Answered in words");
      if (words.length) lines.push([body.questions.length > 1 ? q.header || q.prompt : "", ...words].filter(Boolean).join(" · "));
    }
    if (lines.length) out.set(id, lines);
  }
  return out;
}
