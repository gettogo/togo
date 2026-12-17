// Random event orders against a simple model: the native side's own copy.
// Whatever mix of parts, growth, gaps, resets, reconnects, epoch changes,
// early events, late replies of old streams, body repairs, history pages and
// drafts typed here arrives, once the stream is quiet the window must hold
// exactly that copy, and nothing from an old stream may show.

import { describe, expect, it } from "vitest";
import type { Message, Row } from "../seam/records";
import type { Ask, Grow, Key, Local } from "../seam/types";
import { FakeNative, flush, ManualTimers, nativeDraft, type EventBody } from "./fake-native";
import { pending } from "./apply";
import { conv, msg } from "./rows";
import { draft, line } from "./select";
import { createStore, rowKey } from "./store";

function random(seed: number): (n: number) => number {
  let a = seed >>> 0
  return (n) => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = Math.imul(a ^ (a >>> 15), a | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return Math.floor((((t ^ (t >>> 14)) >>> 0) / 4294967296) * n)
  }
}

const ALPHABET = ["a", "b", "Δ", "é", "😀", " "]

type Stats = { streams: number, repairs: number, epochs: number, late: number, pages: number, saves: number }

const LATE = "LATE"

async function trial(seed: number): Promise<Stats> {
  const r = random(seed)
  const native = new FakeNative()
  const timers = new ManualTimers()
  const store = createStore(native, { timers, retry: { base: 10, max: 10, attempts: 1_000 } })
  const world = new Map<string, Row>()
  // Each epoch has its own drafts; the native side never sends an old one.
  let epoch = 1
  let drafts = new Map<string, Local>()
  // Older messages per conversation, served in pages; never changed.
  const archive = new Map<string, Message[]>()
  const stats: Stats = { streams: 0, repairs: 0, epochs: 0, late: 0, pages: 0, saves: 0 }
  let revs = 0
  let badTokens = 0
  // The last text typed here per conversation, while it is still the
  // window's to keep: another window's save or taking theirs ends that.
  const typed = new Map<string, string>()
  const type = (c: string, t: string) => { typed.set(c, t); store.editDraft(c, t) }
  const put = (row: Row) => world.set(rowKey(row.kind, row.id), row)
  for (let i = 0; i < 4; i++) {
    put(conv(`c${i}`))
    archive.set(`c${i}`, Array.from({ length: 12 }, (_, k) => msg(`a${i}-${k + 1}`, String(k + 1), { conversationId: `c${i}`, body: `old ${i}.${k + 1}` })))
  }
  for (let i = 0; i < 6; i++) put(msg(`m${i}`, String(100 + i * 4 + (i % 4)), { conversationId: `c${i % 4}` }))
  // Old messages kept live on their own, as for an open request or a late change.
  for (let i = 0; i < 4; i++) { put(archive.get(`c${i}`)![1]!); put(archive.get(`c${i}`)![6]!) }

  const text = () => Array.from({ length: 1 + r(4) }, () => ALPHABET[r(ALPHABET.length)]).join("")
  const messages = () => [...world.values()].filter((x): x is Message => x.kind === "message")

  // Sends a fresh copy, split into parts, before or after the reply.
  async function serveSubscribe(): Promise<void> {
    while (native.open("subscribe").length > 0) {
      const rows = [...world.values()]
      const cut = r(rows.length + 1)
      const parts: EventBody[] = [rows.slice(0, cut), rows.slice(cut)].map((entries, part) => ({
        type: "copy", hostId: "h", epoch: `e${epoch}`, cursor: `k${revs}`, part, last: part === 1,
        state: { phase: "following", machine: "m", verifiedAt: null }, entries, drafts: part === 0 ? [...drafts.values()] : [],
      }))
      if (r(2) === 0) {
        native.emit(parts[0]!)
        native.answer("subscribe", { ok: true })
        await flush()
        native.emit(parts[1]!)
      } else {
        native.answer("subscribe", { ok: true })
        await flush()
        for (const p of parts) native.emit(p)
      }
      await flush()
    }
  }

  // Answers what is asked. Asks of an old stream get late replies with text
  // that must never show; current ones get the truth, or offline now and then.
  async function serve(offline = false): Promise<void> {
    for (const op of ["body", "older", "draft"] as const) {
      for (const ask of native.open(op)) {
        if (ask.op === "subscribe" || ask.op === "ack") continue
        if (ask.stream !== native.stream) { stats.late++; native.answerAsk(ask, late(ask)); continue }
        if (offline) { native.answerAsk(ask, { stream: ask.stream, error: "offline" }); continue }
        native.answerAsk(ask, truth(ask))
      }
    }
    await flush()
  }

  function late(ask: Ask): never {
    const stream = (ask as { stream: string }).stream
    if (ask.op === "body") return { stream, body: LATE, rev: ask.rev } as never
    if (ask.op === "older") return { stream, items: [msg("late", "1", { conversationId: ask.conversationId, body: LATE })] } as never
    return { stream, saved: { conversationId: (ask as { conversationId: string }).conversationId, rev: "late", text: LATE } } as never
  }

  function truth(ask: Ask): never {
    const stream = (ask as { stream: string }).stream
    if (ask.op === "body") {
      stats.repairs++
      const m = world.get(rowKey("message", ask.messageId)) as Message | undefined
      return (m && m.rev === ask.rev ? { stream, body: m.body!, rev: m.rev } : { stream, error: "stale" }) as never
    }
    if (ask.op === "older") {
      stats.pages++
      // A token holds the selection, so later pages do not depend on the anchor staying.
      let below: bigint
      let end: number | null = null
      if (ask.page !== undefined) {
        const [from, at, index] = ask.page.split("|")
        if (from !== stream) { badTokens++; return { stream, error: "stale" } as never }
        below = BigInt(at!)
        end = Number(index)
      } else {
        const anchor = world.get(rowKey("message", ask.before)) as Message | undefined
        below = anchor ? BigInt(anchor.position) : 0n
      }
      const older = (archive.get(ask.conversationId) ?? []).filter((m) => BigInt(m.position) < below)
      end ??= older.length
      const start = Math.max(0, end - 2)
      return { stream, items: older.slice(start, end), ...(start > 0 ? { next: `${stream}|${below}|${start}` } : {}) } as never
    }
    if (ask.op === "draft") {
      stats.saves++
      return { stream, ...nativeDraft(drafts, ask, () => `d${++revs}`) } as never
    }
    throw new Error("unexpected ask")
  }

  store.start()
  await serveSubscribe()

  for (let step = 0; step < 40; step++) {
    const entries: Row[] = [], remove: Key[] = [], grow: Grow[] = [], local: Local[] = []
    // The native side sends one final operation per key in a batch.
    const touched = (id: string) =>
      entries.some((e) => e.id === id) || remove.some((k) => k.id === id) || grow.some((g) => g.key.id === id)
    for (let n = 1 + r(3); n > 0; n--) {
      const op = r(16)
      const ms = messages().filter((m) => !touched(m.id))
      if (op < 3) {
        const id = `m${r(10)}`
        if (touched(id)) continue
        const old = world.get(rowKey("message", id)) as Message | undefined
        const row = msg(id, old?.position ?? String(1 + r(2 ** 20)) + "000000000000", { rev: `r${++revs}`, body: text(), conversationId: old?.conversationId ?? `c${r(4)}` })
        put(row); entries.push(row)
      } else if (op < 4 && ms.length > 0) {
        const m = ms[r(ms.length)]!
        // A conversation keeps a recent message; old ones lie below all of them.
        const recent = messages().filter((x) => x.conversationId === m.conversationId && BigInt(x.position) >= 100n)
        if (BigInt(m.position) >= 100n && recent.length === 1) continue
        world.delete(rowKey("message", m.id)); remove.push({ kind: "message", id: m.id })
        const a = archive.get(m.conversationId)
        if (a) archive.set(m.conversationId, a.filter((x) => x.id !== m.id))
      } else if (op < 8 && ms.length > 0) {
        const m = ms[r(ms.length)]!
        const t = text()
        const next = { ...m, rev: `r${++revs}`, body: m.body! + t } as Message
        // Now and then the window is told an offset it cannot match.
        const from = r(8) === 0 ? m.body!.length + 1 : m.body!.length
        put(next); grow.push({ key: { kind: "message", id: m.id }, rev: next.rev, from, text: t })
      } else if (op < 10) {
        const c = `c${r(4)}`
        // Another window's version, now and then a conflict it keeps with an aside.
        const d: Local = { conversationId: c, rev: `d${++revs}`, text: r(3) === 0 ? "" : text(), ...(r(4) === 0 ? { aside: text() } : {}) }
        drafts.set(c, d); local.push(d)
        typed.delete(c)
      } else if (op < 11) {
        type(`c${r(4)}`, text())
      } else if (op < 12) {
        // Back to the saved text, preferably while a save is out.
        const out = [0, 1, 2, 3].map((i) => `c${i}`).filter((c) => draft(store.getSnapshot(), c).saving)
        const c = out[r(out.length)] ?? `c${r(4)}`
        type(c, draft(store.getSnapshot(), c).saved?.text ?? "")
      } else if (op < 13) {
        store.loadOlder(`c${r(4)}`)
      } else {
        // An old message outside the live set is deleted, preferably one
        // near the top of a history being read again.
        const again = [0, 1, 2, 3].map((i) => `c${i}`).filter((c) => store.getSnapshot().history.get(c)?.refreshing)
        const c = again[r(again.length)] ?? `c${r(4)}`
        const a = archive.get(c)!.filter((x) => !world.has(rowKey("message", x.id)))
        const m = again.includes(c) ? a[a.length - 1 - r(Math.min(4, a.length))] : a[r(a.length)]
        if (!m || touched(m.id) || world.has(rowKey("message", m.id))) continue
        archive.set(c, a.filter((x) => x.id !== m.id)); remove.push({ kind: "message", id: m.id })
      }
    }
    const fault = r(16)
    const parts = 1 + r(3)
    for (let p = 0; p < parts; p++) {
      native.emit({
        type: "batch", cursor: `k${revs}`, part: p, last: p === parts - 1,
        entries: p === 0 ? entries : [], remove: p === parts - 1 ? remove : [], grow: p === parts - 1 ? grow : [],
        drafts: p === 0 ? local : [],
      }, fault === 0 && p === parts - 1 ? { seq: native.seq + 2 } : {})
      if (fault === 1 && p === 0 && parts > 1) { native.emit({ type: "reset", reason: r(2) ? "lag" : "refresh" }); break }
    }
    // Another window's save reached this one after an edit that changed nothing: it wins.
    // So does a choice elsewhere over a pair whose aside already kept mine.
    for (const d of local) {
      const held = store.getSnapshot().drafts.get(d.conversationId)
      if (!held || !pending(held)) typed.delete(d.conversationId)
    }
    if (fault === 2) native.emit({ type: "connection", state: { phase: "offline", machine: "m", verifiedAt: null } })
    if (fault === 3) native.emitTo(0, { type: "batch", cursor: "x", part: 0, last: true, entries: [conv("intruder")], remove: [], grow: [], drafts: [] } as EventBody, "w0", 1)
    if (fault === 4) {
      // A new store history: the native side starts a new epoch with no drafts.
      epoch++; stats.epochs++
      drafts = new Map()
      typed.clear()
      native.emit({ type: "reset", reason: "epoch" })
      // Nothing of the old epoch stays visible while the new copy comes.
      const cleared = store.getSnapshot()
      expect([cleared.rows.size, cleared.drafts.size, cleared.history.size, cleared.bodies.size]).toEqual([0, 0, 0, 0])
      if (r(2) === 0) type(`c${r(4)}`, text())
    }
    if (fault === 5) {
      // A reconnect that follows on from the cursor: no reset, no copy.
      native.emit({ type: "connection", state: { phase: "offline", machine: "m", verifiedAt: null } })
      await flush()
      await serve(true)
      native.emit({ type: "connection", state: { phase: "following", machine: "m", verifiedAt: null } })
    }
    await flush()
    await serveSubscribe()
    timers.advance(r(900))
    if (r(2) === 0) await serve()
    for (let c = 0; c < 4; c++) {
      // History never shows an old message that no longer exists, except the
      // old pages kept on screen while they are read again.
      const exists = new Set((archive.get(`c${c}`) ?? []).map((m) => m.id))
      const h = store.getSnapshot().history.get(`c${c}`)
      if (h && !h.refreshing) for (const k of h.entries.keys()) expect(exists).toContain(k)
      const v = draft(store.getSnapshot(), `c${c}`)
      // A conflict always shows the version that taking theirs takes.
      const state = store.getSnapshot().drafts.get(`c${c}`)
      if (v.conflict !== null) expect(v.conflict).toEqual(v.saved)
      // A third text shows no pair and offers no choice; dropping it shows the stored versions.
      if (state?.third) {
        expect(v.conflict).toBeNull()
        if (r(3) === 0) { store.showSavedDrafts(`c${c}`); typed.delete(`c${c}`) }
      }
      if (v.conflict !== null && r(3) === 0) {
        const shown = v.conflict.text
        if (r(2) === 0) {
          const before = native.open("draft").length
          void store.discardDraft(`c${c}`)
          typed.delete(`c${c}`)
          // Taking theirs writes exactly the text shown, without aside.
          const sent = native.open("draft").slice(before)
          for (const a of sent) expect(a).toMatchObject({ conversationId: `c${c}`, text: shown })
          for (const a of sent) expect(a.op === "draft" && a.aside).toBe(undefined)
        } else void store.keepDraft(`c${c}`)
      }
    }
  }
  native.emit({ type: "connection", state: { phase: "following", machine: "m", verifiedAt: null } })
  for (let i = 0; i < 12; i++) {
    void store.flushDrafts()
    timers.advance(1_000)
    await serve(); await serveSubscribe()
    for (let c = 0; c < 4; c++) store.loadOlder(`c${c}`)
  }
  await serve()

  const s = store.getSnapshot()
  expect(s.sync).toBe("live")
  expect(s.epoch).toBe(`e${epoch}`)
  const sorted = (m: ReadonlyMap<string, unknown>) => [...m.entries()].sort(([a], [b]) => a.localeCompare(b))
  expect(sorted(s.rows)).toEqual(sorted(world))
  expect([...s.bodies.values()].filter((b) => b.state === "loading")).toEqual([])
  expect(JSON.stringify([...s.bodies.values(), ...s.drafts.values()])).not.toContain(LATE)
  expect(badTokens).toBe(0)
  for (let c = 0; c < 4; c++) {
    const id = `c${c}`
    // History holds only what the archive serves, never a removed message.
    const kept = new Map((archive.get(id) ?? []).map((m) => [m.id, m]))
    for (const [k, e] of s.history.get(id)?.entries ?? []) expect(e).toEqual(kept.get(k))
    const l = line(s, id)
    const ids = l.entries.flatMap((e) => e.kind === "message" ? [e.message.id] : [])
    expect(new Set(ids).size).toBe(ids.length)
    // Paging back reaches every old message that still exists before the
    // newest live one.
    let newest = 0n
    for (const e of l.entries) if (e.kind === "message" && e.live && BigInt(e.message.position) > newest) newest = BigInt(e.message.position)
    for (const [k, m] of kept) if (BigInt(m.position) < newest) expect(ids).toContain(k)
    // Drafts: the saved version is the native side's; unsaved text remains only beside a conflict.
    const v = draft(s, id)
    expect(v.saved).toEqual(drafts.get(id) ?? null)
    if (v.dirty) expect(v.conflict).not.toBeNull()
    else expect(v.text).toBe(v.saved?.text ?? "")
    // What was typed last is what the window holds, unless a conflict waits.
    if (typed.has(id) && v.conflict === null) expect(v.text).toBe(typed.get(id))
  }
  stats.streams = native.streams
  return stats
}

describe("random event orders", () => {
  it("end with the native side's copy", async () => {
    const total: Stats = { streams: 0, repairs: 0, epochs: 0, late: 0, pages: 0, saves: 0 }
    for (let seed = 1; seed <= 150; seed++) {
      try {
        const t = await trial(seed)
        for (const k of Object.keys(total) as (keyof Stats)[]) total[k] += t[k]
      } catch (e) { throw new Error(`seed ${seed}: ${(e as Error).message}`) }
    }
    // The trials did take every path.
    expect(total.streams).toBeGreaterThan(300)
    expect(total.repairs).toBeGreaterThan(100)
    expect(total.epochs).toBeGreaterThan(100)
    expect(total.late).toBeGreaterThan(50)
    expect(total.pages).toBeGreaterThan(300)
    expect(total.saves).toBeGreaterThan(300)
  })
})
