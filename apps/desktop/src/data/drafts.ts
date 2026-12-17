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

  constructor(private port: Port, private host: Host, private saveAfterMs: number) {}

  edit(conversationId: string, text: string): void {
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

  save(conversationId: string): Promise<void> {
    const d = this.get(conversationId)
    if (d.unsaved === null) return Promise.resolve()
    const out = this.inflight.get(conversationId)
    if (out) return out
    const stream = this.host.stream()
    if (stream === null) {
      this.held.add(conversationId)
      return Promise.resolve()
    }
    this.stopClock(conversationId)
    const p = this.send(conversationId, d, stream).finally(() => this.inflight.delete(conversationId))
    this.inflight.set(conversationId, p)
    return p
  }

  // Saves everything unsaved now; resolves when done or after two seconds,
  // whichever comes first, so a closing window never hangs.
  async flush(): Promise<void> {
    const work: Promise<void>[] = []
    for (const [c, d] of this.host.snapshot().drafts) {
      const out = this.inflight.get(c)
      if (out) work.push(out.then(() => this.save(c)))
      else if (d.unsaved !== null && d.conflict === null) work.push(this.save(c))
    }
    if (work.length === 0) return
    let timer: unknown = null
    await Promise.race([
      Promise.all(work),
      new Promise<void>((resolve) => { timer = this.host.setTimeout(resolve, FLUSH_MS) }),
    ])
    if (timer !== null) this.host.clearTimeout(timer)
  }

  // A copy is there: saves asked for meanwhile go out now.
  onCopy(): void {
    const held = [...this.held]
    this.held.clear()
    for (const c of held) void this.save(c)
  }

  // The scope is gone: nothing typed before may reach the next one.
  clear(): void {
    for (const id of this.clocks.values()) this.host.clearTimeout(id)
    this.clocks.clear()
    this.inflight.clear()
    this.held.clear()
  }

  private async send(conversationId: string, d: DraftState, stream: string): Promise<void> {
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
