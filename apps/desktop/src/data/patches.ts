// Changed lines read for the view. One change is read once per revision;
// the entry lives until the change's record moves or leaves, so lines are
// never shown for a file as it no longer is.

import type { Port } from "../seam/port";
import type { Reply } from "../seam/types";
import { parsePatch } from "./patch";
import type { PatchState, Snapshot } from "./view";

type Host = {
  snapshot(): Snapshot
  update(patch: Partial<Snapshot>): void
  // The bound stream while reads are allowed, else null.
  stream(): string | null
  setTimeout(fn: () => void, ms: number): unknown
}

// Pause before asking again after busy, per try. After three the entry
// stays failed until the view or the stream asks again.
const AGAIN_MS = 1_000

const key = (id: string) => `change\u0000${id}`

export class Patches {
  // Changes the view wants and has no lines for. The value is the revision
  // a read was refused at as stale, which is not asked for again until the
  // record moves or the stream follows anew; null when nothing was refused.
  private waiting = new Map<string, string | null>()
  // Reads refused as busy in a row, by change.
  private tries = new Map<string, number>()

  constructor(private port: Port, private host: Host) {}

  /** The view shows this change: reads its lines unless they are here or on their way. */
  load(changeId: string): void {
    // A read already out for this revision is the answer; asking again
    // would also forget how often it was refused as busy.
    const s = this.host.snapshot()
    const c = s.rows.get(key(changeId))
    const now = s.patches.get(changeId)
    if (c?.kind === "change" && now?.state === "reading" && now.rev === c.rev) return
    this.waiting.delete(changeId)
    this.tries.delete(changeId)
    this.read(changeId)
  }

  /**
   * Reads what is still wanted. After a batch that is a change whose record
   * moved; with a fresh copy, or once following again, also what failed or
   * was refused.
   */
  resume(fresh: boolean): void {
    const s = this.host.snapshot()
    if (fresh) for (const [id, p] of s.patches) if (p.state === "failed") this.waiting.set(id, null)
    for (const [id, refused] of [...this.waiting]) {
      const c = s.rows.get(key(id))
      if (c?.kind === "change" && (fresh || refused !== c.rev)) this.read(id)
    }
  }

  /** Another host or epoch: nothing read or refused before says anything about its changes. */
  clear(): void {
    this.waiting.clear()
    this.tries.clear()
  }

  /** Drops entries whose change left or shows another revision; called with every new set of rows. */
  prune(rows: Snapshot["rows"], patches: Snapshot["patches"]): Snapshot["patches"] {
    let next: Map<string, PatchState> | null = null
    for (const [id, p] of patches) {
      const row = rows.get(key(id))
      if (row?.kind === "change" && row.rev === p.rev) continue
      // A record that cannot be read just now proves no new revision.
      if (row?.kind === "unreadable") continue
      next ??= new Map(patches)
      next.delete(id)
      // The view was shown these lines; the new ones are read in their place.
      if (row?.kind === "change") this.waiting.set(id, null)
    }
    for (const id of [...this.waiting.keys(), ...this.tries.keys()]) {
      if (!rows.has(key(id))) { this.waiting.delete(id); this.tries.delete(id) }
    }
    return next ?? patches
  }

  private read(changeId: string): void {
    const s = this.host.snapshot()
    const c = s.rows.get(key(changeId))
    if (c?.kind !== "change") return
    const now = s.patches.get(changeId)
    if (now && now.rev === c.rev && now.state !== "failed") return
    const stream = this.host.stream()
    if (stream === null) {
      if (!this.waiting.has(changeId)) this.waiting.set(changeId, null)
      return
    }
    this.waiting.delete(changeId)
    const mine: PatchState = { rev: c.rev, state: "reading" }
    this.set(changeId, mine)
    void this.ask(stream, changeId, mine)
  }

  private async ask(stream: string, changeId: string, mine: PatchState): Promise<void> {
    const { rev } = mine
    let reply: Reply | null = null
    try { reply = await this.port.patch({ stream, changeId, rev }) } catch { reply = null }
    // Only the entry this read made may be completed: the record may have
    // moved or left, or the scope was lost, and another read went out since.
    if (this.host.snapshot().patches.get(changeId) !== mine) return
    if (this.host.stream() !== stream) {
      // The stream it was asked on is gone; its reply says nothing about this one.
      this.drop(changeId)
      this.waiting.set(changeId, null)
      return this.read(changeId)
    }
    if (reply && "body" in reply && reply.rev === rev) {
      // One change is one file. Text is data: what cannot be read gives no file.
      const files = typeof reply.body === "string" ? parsePatch(reply.body) : []
      this.tries.delete(changeId)
      return this.set(changeId, { rev, state: "ready", file: files.length === 1 ? files[0]! : null })
    }
    if (reply && "error" in reply && reply.error === "stale") {
      // The native side holds another revision; its record is on the way.
      this.drop(changeId)
      this.waiting.set(changeId, rev)
      return
    }
    const failed: PatchState = { rev, state: "failed" }
    this.set(changeId, failed)
    // Busy is no disconnect: nothing else would ask again, so this does, a few times.
    const tries = (this.tries.get(changeId) ?? 0) + 1
    if (!reply || !("error" in reply) || reply.error !== "busy" || tries > 3) return
    this.tries.set(changeId, tries)
    this.host.setTimeout(() => {
      if (this.host.snapshot().patches.get(changeId) === failed) this.read(changeId)
    }, AGAIN_MS * tries)
  }

  private set(changeId: string, p: PatchState): void {
    const patches = new Map(this.host.snapshot().patches)
    patches.set(changeId, p)
    this.host.update({ patches })
  }

  private drop(changeId: string): void {
    const patches = new Map(this.host.snapshot().patches)
    patches.delete(changeId)
    this.host.update({ patches })
  }
}
