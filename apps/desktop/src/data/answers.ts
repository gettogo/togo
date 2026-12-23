// Answers sent from this window. One request has at most one answer on its
// way; the entry lives until the request's record changes, so a press can
// never go out twice for the question as it was shown.

import type { Port } from "../seam/port";
import { matches, wordsIssue } from "./form";
import type { Answer, Reply } from "../seam/types";
import type { AnswerState, Snapshot } from "./view";
import { answerable, offeredRequest } from "./select";

type Host = {
  snapshot(): Snapshot
  update(patch: Partial<Snapshot>): void
  stream(): string | null
}

// Nothing was written for these: the question can be answered again.
const NOT_WRITTEN = new Set(["offline", "stale", "busy", "inactive", "closed", "storage", "limit"])

export class Answers {
  constructor(private port: Port, private host: Host) {}

  /**
   * Sends one answer for the request exactly as the press saw it: the stream
   * and the revision that were on screen. A press that outlived either sends
   * nothing. Resolves when the answer's fate is known here.
   */
  async send(shown: { stream: string | null, requestId: string, rev: string }, input: string | Answer): Promise<void> {
    const { requestId, rev } = shown
    const s = this.host.snapshot()
    const stream = this.host.stream()
    const can = answerable(s, requestId)
    if (!stream || stream !== shown.stream || !can || can.rev !== rev) return
    const r = s.rows.get(`request\u0000${requestId}`)
    if (r?.kind !== "request") return
    const c = s.rows.get(`conversation\u0000${r.conversationId}`)
    if (c?.kind !== "conversation") return
    const answer = typeof input === "string" ? { choiceId: input } : input
    if (answer.answers) {
      const { form } = offeredRequest(r, c.agent)
      if (!form || !matches(form.questions, answer.answers, c.agent)) return
    } else {
      const choices = r.choices ?? []
      const pick = choices.find((x) => x.id === answer.choiceId)
      if (!pick || !can.choices.includes(pick.id)) return
      if (pick.acceptsText ? wordsIssue(c.agent, choices.filter((x) => !x.acceptsText), answer.text ?? "") : answer.text !== undefined) return
    }
    // Never put typed answers in the snapshot or in a receipt.
    const mine: AnswerState = { rev, ...(answer.choiceId ? { choiceId: answer.choiceId } : {}), phase: "sending" }
    this.set(requestId, mine)
    let reply: Reply | null = null
    try { reply = await this.port.answer({ ...answer, stream, requestId, requestRev: rev }) } catch { reply = null }
    // Only this very send may be completed: the record may have moved on, or
    // the scope was lost and another answer for the same revision went out since.
    if (this.host.snapshot().answers.get(requestId) !== mine) return
    this.set(requestId, { ...mine, ...this.fate(reply) })
    if (reply && "error" in reply && reply.error === "unsupported") this.host.update({ answering: false })
  }

  /** Drops entries whose request left or shows another revision; called with every new set of rows. */
  prune(rows: Snapshot["rows"], answers: Snapshot["answers"]): Snapshot["answers"] {
    let next: Map<string, AnswerState> | null = null
    for (const [id, a] of answers) {
      const row = rows.get(`request\u0000${id}`)
      if (row?.kind === "request" && row.rev === a.rev) continue
      // A record that cannot be read just now proves no new revision.
      if (row?.kind === "unreadable") continue
      next ??= new Map(answers)
      next.delete(id)
    }
    return next ?? answers
  }

  private fate(reply: Reply | null): Pick<AnswerState, "phase" | "reason"> {
    // A broken bridge after the call went out: it may have been written.
    if (!reply) return { phase: "unknown" }
    if ("receipt" in reply) {
      const r = reply.receipt
      if (r.state === "refused" || r.state === "withdrawn") return { phase: "refused", reason: r.reason ?? r.state }
      if (r.state === "uncertain") return { phase: "unknown" }
      return { phase: "sent" }
    }
    if ("error" in reply) {
      if (reply.error === "unsupported") return { phase: "refused", reason: "unsupported" }
      if (NOT_WRITTEN.has(reply.error)) return { phase: "refused", reason: reply.error }
    }
    return { phase: "unknown" }
  }

  private set(requestId: string, a: AnswerState): void {
    const answers = new Map(this.host.snapshot().answers)
    answers.set(requestId, a)
    this.host.update({ answers })
  }
}
