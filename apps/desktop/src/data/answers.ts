// Answers sent from this window. One request has at most one answer on its
// way; the entry lives until the request's record changes, so a press can
// never go out twice for the question as it was shown.

import type { Port } from "../seam/port";
import type { Reply } from "../seam/types";
import type { AnswerState, Snapshot } from "./view";
import { answerable } from "./select";

type Host = {
  snapshot(): Snapshot
  update(patch: Partial<Snapshot>): void
  stream(): string | null
}

// Nothing was written for these: the question can be answered again.
const NOT_WRITTEN = new Set(["offline", "stale", "busy", "inactive", "closed", "storage", "limit"])

export class Answers {
  constructor(private port: Port, private host: Host) {}

  /** Sends one answer for the request as the snapshot shows it now. Resolves when its fate is known here. */
  async send(requestId: string, choiceId: string): Promise<void> {
    const s = this.host.snapshot()
    const stream = this.host.stream()
    const can = answerable(s, requestId)
    if (!stream || !can || !can.choices.includes(choiceId)) return
    const rev = can.rev
    this.set(requestId, { rev, choiceId, phase: "sending" })
    let reply: Reply | null = null
    try { reply = await this.port.answer({ stream, requestId, requestRev: rev, choiceId }) } catch { reply = null }
    // The record moved on, or the scope was lost: its own state tells the truth now.
    const now = this.host.snapshot().answers.get(requestId)
    if (!now || now.rev !== rev || now.phase !== "sending") return
    this.set(requestId, { rev, choiceId, ...this.fate(reply) })
    if (reply && "error" in reply && reply.error === "unsupported") this.host.update({ answering: false })
  }

  /** Drops entries whose request changed or left; called with every new set of rows. */
  prune(rows: Snapshot["rows"], answers: Snapshot["answers"]): Snapshot["answers"] {
    let next: Map<string, AnswerState> | null = null
    for (const [id, a] of answers) {
      const row = rows.get(`request\u0000${id}`)
      if (row?.kind === "request" && row.rev === a.rev) continue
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
