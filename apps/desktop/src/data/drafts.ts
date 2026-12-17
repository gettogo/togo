// Drafts typed in this window. Each conversation saves on its own clock a
// moment after typing stops. A reply counts only for the stream and scope it
// was asked on; edits made while a save is in flight are never lost.
//
// A conflict is kept on this computer at once: the other text stays the
// saved one and mine is written beside it as aside. Only a choice by the
// person writes over the pair, with the winner and no aside.

import type { Port } from "../seam/port";
import type { Local, Reply } from "../seam/types";
import { automaticWrite, NO_DRAFT, ownAside, pending, showStored, thirdText, type DraftWrite } from "./apply";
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

type Winner = "mine" | "theirs"
// A choice holds what was on screen when it was made.
type Choice = { winner: Winner, rev: string, theirs: string, mine: string }
type Kind = "auto" | Choice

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

  // Use the other. Without a conflict it only drops what was typed here; a
  // third text offers no choice.
  discard(conversationId: string): Promise<void> {
    const d = this.get(conversationId)
    if (d.third) return Promise.resolve()
    if (d.conflict !== null) return this.choose(conversationId, "theirs")
    this.stopClock(conversationId)
    if (this.host.snapshot().drafts.has(conversationId)) {
      this.set(conversationId, { ...d, unsaved: null, base: d.saved?.rev ?? null, error: null })
    }
    return Promise.resolve()
  }

  // An automatic save: from the clock, a flush, a held edit, a reconnect or
  // a version that arrived. It never writes over a conflict.
  save(conversationId: string): Promise<void> {
    return this.request(conversationId, "auto", this.host.fence().scope)
  }

  // Keep mine, chosen by the person.
  keep(conversationId: string): Promise<void> {
    return this.choose(conversationId, "mine")
  }

  // Drops a third text, once the person has copied it or confirmed, and
  // shows the stored versions. Writes nothing.
  showSaved(conversationId: string): void {
    const d = this.get(conversationId)
    if (!d.third) return
    this.stopClock(conversationId)
    this.set(conversationId, showStored(d))
  }

  // A choice: one write of the winner, bound to the revision and both texts
  // on screen at the press, also while it waits behind a write still out.
  // If the pair has changed by then, nothing is written and the new pair is
  // what the window shows.
  private choose(conversationId: string, winner: Winner): Promise<void> {
    const d = this.get(conversationId)
    const pair = d.conflict
    const mine = d.unsaved ?? pair?.aside
    if (d.third || pair === null || mine === undefined) return Promise.resolve()
    const choice: Choice = { winner, rev: pair.rev, theirs: pair.text, mine }
    const scope = this.host.fence().scope
    const out = this.inflight.get(conversationId)
    if (out) return out.then(() => this.request(conversationId, choice, scope))
    return this.request(conversationId, choice, scope)
  }

  private request(conversationId: string, kind: Kind, scope: number): Promise<void> {
    const out = this.inflight.get(conversationId)
    if (out) return out
    if (this.write(conversationId, kind, scope) === null) return Promise.resolve()
    const stream = this.host.stream()
    if (stream === null) {
      // A choice is not carried into a later copy; an automatic save is.
      if (kind === "auto") this.held.add(conversationId)
      else this.set(conversationId, { ...this.get(conversationId), error: "offline" })
      return Promise.resolve()
    }
    this.stopClock(conversationId)
    const p = this.send(conversationId, stream, kind, scope).finally(() => this.inflight.delete(conversationId))
    this.inflight.set(conversationId, p)
    return p
  }

  // Worked out again right before every write: nothing if the scope changed
  // since it was asked for; a choice only while the conflict stands.
  private write(conversationId: string, kind: Kind, scope: number): DraftWrite | null {
    if (scope !== this.host.fence().scope) return null
    const d = this.get(conversationId)
    if (kind === "auto") return automaticWrite(d)
    const pair = d.conflict
    if (d.third || pair === null) return null
    if (pair.rev !== kind.rev || pair.text !== kind.theirs || (d.unsaved ?? pair.aside) !== kind.mine) return null
    return { base: kind.rev, text: kind.winner === "mine" ? kind.mine : kind.theirs }
  }

  // Closing: editing stops, and everything typed is saved as it is now.
  // Resolves once every text is acknowledged as it stands, mine beside a
  // conflict included, or after two seconds, with the conversations whose
  // text is still not acknowledged.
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
      const todo = this.drafts().filter(([, d]) => automaticWrite(d) !== null).map(([c]) => c)
      if (todo.length === 0 && this.inflight.size === 0) break
      const work = todo.map((c) => this.inflight.get(c) ?? this.save(c))
      // Nothing could go out (no stream, or the reconnect is under way):
      // wait for the next copy or the deadline.
      if (this.inflight.size === 0 || ++rounds > 20) await Promise.race([this.change(), deadline])
      else await Promise.race([Promise.all([...work, ...this.inflight.values()]), deadline])
    }
    this.stopDeadline?.()
    this.stopDeadline = null
    return this.drafts().filter(([, d]) => pending(d)).map(([c]) => c)
  }

  // Closing was called off: editing returns.
  reopen(): void {
    this.closing = false
    this.host.update({ closing: false })
  }

  // A copy is there: saves asked for meanwhile go out now.
  onCopy(): void {
    const held = [...this.held]
    this.held.clear()
    for (const c of held) void this.save(c)
    for (const [c] of this.drafts()) this.arm(c)
    this.wake()
  }

  // Versions arrived from elsewhere; a conflict they open is kept at once.
  onVersions(conversationIds: string[]): void {
    for (const c of conversationIds) this.arm(c)
  }

  // The scope is gone: nothing typed before may reach the next one.
  clear(): void {
    for (const id of this.clocks.values()) this.host.clearTimeout(id)
    this.clocks.clear()
    this.inflight.clear()
    this.held.clear()
    this.wake()
  }

  private async send(conversationId: string, stream: string, kind: Kind, scope: number): Promise<void> {
    const w = this.write(conversationId, kind, scope)
    if (w === null) return
    const d = this.get(conversationId)
    const edits = d.edits
    const fence = this.host.fence()
    this.set(conversationId, { ...d, saving: true, error: null, ...(w.aside !== undefined ? { asideSent: w.aside } : {}) })
    let reply: Reply
    try {
      reply = await this.port.draft({ stream, conversationId, ...w })
    } catch {
      if (!this.current(fence)) return
      this.set(conversationId, { ...this.get(conversationId), saving: false, error: "busy" })
      return this.host.broken(fence.attempt)
    }
    if (fence.scope !== this.host.fence().scope) return
    const now = this.get(conversationId)
    if (fence.attempt !== this.host.fence().attempt) {
      // The stream moved on; whether it was saved is unknown. An automatic
      // write goes out again, where a conflict with itself resolves; a
      // choice waits to be made again.
      this.set(conversationId, { ...now, saving: false })
      if (this.host.stream() === null) this.held.add(conversationId)
      else this.arm(conversationId)
      return
    }
    const changed = now.edits !== edits
    if ("saved" in reply) this.saved(conversationId, now, reply.saved, changed)
    else if ("error" in reply && reply.error === "conflict") this.conflict(conversationId, now, reply.current, w, kind)
    else this.set(conversationId, { ...now, saving: false, error: "error" in reply ? reply.error : "busy" })
  }

  private saved(conversationId: string, now: DraftState, l: Local, changed: boolean): void {
    if (l.aside !== undefined) {
      // Mine is kept beside the other text; typing since goes out next.
      const unsaved = changed && now.unsaved !== null ? now.unsaved : l.aside
      this.set(conversationId, { ...now, saved: l, conflict: l, unsaved, base: l.rev, saving: false, third: false, error: null })
    } else {
      const unsaved = changed && now.unsaved !== l.text ? now.unsaved : null
      this.set(conversationId, {
        ...now, saved: l, unsaved, base: l.rev, saving: false, conflict: null, third: false, asideSent: null, error: null,
      })
    }
    this.arm(conversationId)
  }

  private conflict(conversationId: string, now: DraftState, current: Local, w: DraftWrite, kind: Kind): void {
    // A refused choice for theirs leaves mine as it was before the choice.
    const mine = now.unsaved ?? (kind !== "auto" && kind.winner === "theirs" ? null : w.aside ?? w.text)
    const base = { ...now, saved: current, base: current.rev, saving: false, error: null }
    if (current.aside !== undefined) {
      // A pair is open. When it keeps another window's text, mine is not
      // written over it and the base does not move to a revision whose text
      // this window has not shown: mine stays on screen, only here.
      const other = mine !== null && mine !== current.aside && mine !== current.text && !ownAside(now, current)
      if (other) {
        this.set(conversationId, thirdText(now, current, mine))
      } else {
        this.set(conversationId, { ...base, conflict: current, unsaved: mine === current.text ? current.aside : mine ?? current.aside, third: false })
      }
    } else if (mine === null || mine === current.text) {
      this.set(conversationId, { ...base, conflict: null, unsaved: null, third: false })
    } else {
      // A new conflict: kept at once with mine as aside.
      this.set(conversationId, { ...base, conflict: current, unsaved: mine, third: false })
    }
    this.arm(conversationId)
  }

  private current(f: Fence): boolean {
    const now = this.host.fence()
    return f.attempt === now.attempt && f.scope === now.scope
  }

  // Schedules the automatic write, if there is one to make. Plain text waits
  // for typing to pause; a conflict is kept without waiting.
  private arm(conversationId: string): void {
    this.stopClock(conversationId)
    const d = this.get(conversationId)
    if (d.saving || automaticWrite(d) === null) return
    const wait = d.conflict !== null && d.conflict.aside === undefined ? 0 : this.saveAfterMs
    this.clocks.set(conversationId, this.host.setTimeout(() => {
      this.clocks.delete(conversationId)
      void this.save(conversationId)
    }, wait))
  }

  private stopClock(conversationId: string): void {
    const id = this.clocks.get(conversationId)
    if (id !== undefined) this.host.clearTimeout(id)
    this.clocks.delete(conversationId)
  }

  private change(): Promise<void> {
    return new Promise((resolve) => this.waiting.push(resolve))
  }

  private wake(): void {
    const waiting = this.waiting
    this.waiting = []
    for (const w of waiting) w()
  }

  private drafts(): [string, DraftState][] {
    return [...this.host.snapshot().drafts]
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
