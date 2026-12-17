// Drafts typed in this window. Each conversation saves on its own clock a
// moment after typing stops. A reply counts only for the stream and scope it
// was asked on; edits made while a save is in flight are never lost.

import type { Port } from "../seam/port";
import type { Reply } from "../seam/types";
import { NO_DRAFT } from "./apply";
import type { DraftState, Snapshot } from "./view";

export type Fence = { attempt: number, scope: number }

type Host = {
  snapshot(): Snapshot
  update(patch: Partial<Snapshot>): void
  // The stream while the window holds a copy it may write against, else null.
  stream(): string | null
  fence(): Fence
  broken(attempt: number): void
  setTimeout(fn: () => void, ms: number): unknown
  clearTimeout(id: unknown): void
}

// How long close waits for drafts to be saved.
const FLUSH_MS = 2_000

export class Drafts {
  private clocks = new Map<string, unknown>()
  private inflight = new Map<string, Promise<void>>()
  // Saves asked for while there was no copy to write against.
  private held = new Set<string>()
  // While the window closes nothing more is typed.
  private closing = false
  private waiting: (() => void)[] = []
  private stopDeadline: (() => void) | null = null

  constructor(private port: Port, private host: Host, private saveAfterMs: number) {}

  edit(conversationId: string, text: string): void {
    if (this.closing) return
    const d = this.get(conversationId)
    // While a save is out or a conflict is shown, every edit counts, even
    // one back to the saved text.
    const keep = d.saving || d.conflict !== null || text !== (d.saved?.text ?? "")
    const fresh = d.unsaved === null && !d.saving
    this.set(conversationId, {
      ...d, unsaved: keep ? text : null, base: fresh ? d.saved?.rev ?? null : d.base, edits: d.edits + 1, error: null,
    })
    this.arm(conversationId)
  }

  discard(conversationId: string): void {
    const d = this.host.snapshot().drafts.get(conversationId)
    this.stopClock(conversationId)
    if (d) this.set(conversationId, { ...d, unsaved: null, base: d.saved?.rev ?? null, conflict: null, error: null })
  }

  // An automatic save: from the clock, a flush, a held edit or a reconnect.
  // It never writes while the conversation shows a conflict.
  save(conversationId: string): Promise<void> {
    return this.request(conversationId, false, this.host.fence().scope)
  }

  // Keep mine, chosen by the person: one write of mine over the version
  // shown, after any save still out, and only in the scope it was chosen in.
  keep(conversationId: string): Promise<void> {
    const scope = this.host.fence().scope
    const out = this.inflight.get(conversationId)
    if (out) return out.then(() => this.request(conversationId, true, scope))
    return this.request(conversationId, true, scope)
  }

  private request(conversationId: string, chosen: boolean, scope: number): Promise<void> {
    const d = this.get(conversationId)
    if (d.unsaved === null) return Promise.resolve()
    const out = this.inflight.get(conversationId)
    if (out) return out
    if (!this.writable(conversationId, chosen, scope)) return Promise.resolve()
    const stream = this.host.stream()
    if (stream === null) {
      // A choice is not carried into a later copy; an automatic save is.
      if (chosen) this.set(conversationId, { ...d, error: "offline" })
      else this.held.add(conversationId)
      return Promise.resolve()
    }
    this.stopClock(conversationId)
    const p = this.send(conversationId, stream, chosen, scope).finally(() => this.inflight.delete(conversationId))
    this.inflight.set(conversationId, p)
    return p
  }

  // Checked right before every write: something to write, the same scope as
  // when it was asked for, and no conflict unless the person chose to keep mine.
  private writable(conversationId: string, chosen: boolean, scope: number): boolean {
    const d = this.get(conversationId)
    return d.unsaved !== null && scope === this.host.fence().scope && (chosen || d.conflict === null)
  }

  // Closing: editing stops, and everything typed is saved as it is now.
  // Resolves once every text is acknowledged at its current state, or after
  // two seconds, with the conversations whose text is still not saved: those
  // left at the deadline and those with an open conflict, which nothing
  // writes without a choice.
  async flush(): Promise<string[]> {
    this.closing = true
    this.host.update({ closing: true })
    let expired = false
    const deadline = new Promise<void>((resolve) => {
      const id = this.host.setTimeout(() => { expired = true; resolve() }, FLUSH_MS)
      this.stopDeadline = () => this.host.clearTimeout(id)
    })
    let rounds = 0
    while (!expired) {
      const todo = this.unsaved().filter((c) => this.get(c).conflict === null)
      if (todo.length === 0 && this.inflight.size === 0) break
      const work = todo.map((c) => this.inflight.get(c) ?? this.save(c))
      // Nothing could go out (no stream, or the reconnect is under way):
      // wait for the next copy or the deadline.
      if (this.inflight.size === 0 || ++rounds > 20) await Promise.race([this.change(), deadline])
      else await Promise.race([Promise.all([...work, ...this.inflight.values()]), deadline])
    }
    this.stopDeadline?.()
    this.stopDeadline = null
    return this.unsaved()
  }

  // Closing was called off: editing returns.
  reopen(): void {
    this.closing = false
    this.host.update({ closing: false })
  }

  private unsaved(): string[] {
    return [...this.host.snapshot().drafts].filter(([, d]) => d.unsaved !== null || d.saving).map(([c]) => c)
  }

  private change(): Promise<void> {
    return new Promise((resolve) => this.waiting.push(resolve))
  }

  private wake(): void {
    const waiting = this.waiting
    this.waiting = []
    for (const w of waiting) w()
  }


  // A copy is there: saves asked for meanwhile go out now.
  onCopy(): void {
    const held = [...this.held]
    this.held.clear()
    for (const c of held) void this.save(c)
    this.wake()
  }

  // The scope is gone: nothing typed before may reach the next one.
  clear(): void {
    for (const id of this.clocks.values()) this.host.clearTimeout(id)
    this.clocks.clear()
    this.inflight.clear()
    this.held.clear()
    this.wake()
  }

  private async send(conversationId: string, stream: string, chosen: boolean, scope: number): Promise<void> {
    if (!this.writable(conversationId, chosen, scope)) return
    const d = this.get(conversationId)
    const text = d.unsaved!
    const edits = d.edits
    const fence = this.host.fence()
    this.set(conversationId, { ...d, saving: true, error: null })
    let reply: Reply
    try {
      reply = await this.port.draft({ stream, conversationId, base: d.base, text })
    } catch {
      if (!this.current(fence)) return
      this.set(conversationId, { ...this.get(conversationId), saving: false, error: "busy" })
      return this.host.broken(fence.attempt)
    }
    if (fence.scope !== this.host.fence().scope) return
    const now = this.get(conversationId)
    if (fence.attempt !== this.host.fence().attempt) {
      // The stream moved on; whether it was saved is unknown. The text stays
      // unsaved and goes out again, where a conflict with itself resolves.
      this.set(conversationId, { ...now, saving: false })
      if (this.host.stream() === null) this.held.add(conversationId)
      else this.arm(conversationId)
      return
    }
    const changed = now.edits !== edits
    if ("saved" in reply) {
      const unsaved = changed && now.unsaved !== reply.saved.text ? now.unsaved : null
      this.set(conversationId, { ...now, saved: reply.saved, unsaved, base: reply.saved.rev, saving: false, conflict: null, error: null })
      if (unsaved !== null) this.arm(conversationId)
    } else if ("error" in reply && reply.error === "conflict") {
      const mine = now.unsaved ?? text
      const same = mine === reply.current.text
      // Their version becomes the base; the text typed here stays unless it is the same.
      this.set(conversationId, {
        ...now, saved: reply.current, unsaved: same ? null : mine, base: reply.current.rev, saving: false,
        conflict: same ? null : reply.current, error: null,
      })
    } else {
      this.set(conversationId, { ...now, saving: false, error: "error" in reply ? reply.error : "busy" })
    }
  }

  private current(f: Fence): boolean {
    const now = this.host.fence()
    return f.attempt === now.attempt && f.scope === now.scope
  }

  private arm(conversationId: string): void {
    this.stopClock(conversationId)
    const d = this.get(conversationId)
    if (d.unsaved === null || d.conflict !== null || d.saving) return
    this.clocks.set(conversationId, this.host.setTimeout(() => {
      this.clocks.delete(conversationId)
      void this.save(conversationId)
    }, this.saveAfterMs))
  }

  private stopClock(conversationId: string): void {
    const id = this.clocks.get(conversationId)
    if (id !== undefined) this.host.clearTimeout(id)
    this.clocks.delete(conversationId)
  }

  private get(conversationId: string): DraftState {
    return this.host.snapshot().drafts.get(conversationId) ?? NO_DRAFT
  }

  private set(conversationId: string, d: DraftState): void {
    const drafts = new Map(this.host.snapshot().drafts)
    drafts.set(conversationId, d)
    this.host.update({ drafts })
  }
}
