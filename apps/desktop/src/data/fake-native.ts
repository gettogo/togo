// A hand-driven native side for the store's tests: every event and reply is
// sent by the test, so each rule can be checked on its own.

import type { Port } from "../seam/port";
import type { Ask, Event, Reply } from "../seam/types";

type Deferred = { ask: Ask, resolve: (r: Reply) => void, reject: (e: unknown) => void, done?: boolean }
type Body<E> = E extends unknown ? Omit<E, "stream" | "seq"> : never
export type EventBody = Body<Event>

export class FakeNative implements Port {
  asks: Deferred[] = []
  listeners: ((e: Event) => void)[] = []
  streams = 0
  seq = 0
  // Replies acks at once unless a test holds them.
  autoAck = true
  // Sends these events inside subscribe, before its reply.
  early: EventBody[] = []

  get stream(): string { return `w${this.streams}` }

  subscribe(listener: (e: Event) => void): Promise<Reply> {
    this.streams++
    this.seq = 0
    this.listeners.push(listener)
    for (const e of this.early) this.emit(e)
    this.early = []
    return this.hold({ op: "subscribe" })
  }
  ack(ask: Omit<Extract<Ask, { op: "ack" }>, "op">): Promise<Reply> {
    if (this.autoAck) {
      this.asks.push({ ask: { op: "ack", ...ask }, resolve: () => {}, reject: () => {}, done: true })
      return Promise.resolve({ stream: ask.stream, ok: true })
    }
    return this.hold({ op: "ack", ...ask })
  }
  older(ask: Omit<Extract<Ask, { op: "older" }>, "op">) { return this.hold({ op: "older", ...ask }) }
  body(ask: Omit<Extract<Ask, { op: "body" }>, "op">) { return this.hold({ op: "body", ...ask }) }
  draft(ask: Omit<Extract<Ask, { op: "draft" }>, "op">) { return this.hold({ op: "draft", ...ask }) }

  private hold(ask: Ask): Promise<Reply> {
    return new Promise((resolve, reject) => this.asks.push({ ask, resolve, reject }))
  }

  // The next event on the newest stream, numbered in order.
  emit(e: EventBody, opts: { stream?: string, seq?: number } = {}): void {
    const event = { ...e, stream: opts.stream ?? this.stream, seq: opts.seq ?? ++this.seq } as Event
    this.listeners.at(-1)!(event)
  }

  // Sends an event to the listener of an earlier subscribe.
  emitTo(index: number, e: EventBody, stream: string, seq: number): void {
    this.listeners[index]!({ ...e, stream, seq } as Event)
  }

  // Answers the oldest unanswered ask of this kind.
  answer(op: Ask["op"], reply: Omit<Reply, "stream"> | ((ask: Ask) => Reply), stream = this.stream): Ask {
    const d = this.asks.find((a) => a.ask.op === op && !a.done)
    if (!d) throw new Error(`no pending ${op}`)
    d.done = true
    d.resolve(typeof reply === "function" ? reply(d.ask) : { stream, ...reply } as Reply)
    return d.ask
  }

  // Answers this very ask; an ask of an old stream can get a late reply.
  answerAsk(ask: Ask, reply: Reply): void {
    const d = this.asks.find((x) => x.ask === ask && !x.done)
    if (!d) throw new Error("ask already answered")
    d.done = true
    d.resolve(reply)
  }

  fail(op: Ask["op"]): void {
    const d = this.asks.find((a) => a.ask.op === op && !a.done)
    if (!d) throw new Error(`no pending ${op}`)
    d.done = true
    d.reject(new Error("bridge"))
  }

  open(op: Ask["op"]): Ask[] {
    return this.asks.filter((a) => a.ask.op === op && !a.done).map((a) => a.ask)
  }

  acks(): number[] {
    return this.asks.flatMap((a) => a.ask.op === "ack" ? [a.ask.seq] : [])
  }
}

export const flush = async (): Promise<void> => {
  for (let i = 0; i < 10; i++) await Promise.resolve()
}

// Manual timers so retries can be stepped.
export class ManualTimers {
  now = 0
  private queue: { at: number, fn: () => void, id: number }[] = []
  private ids = 0
  setTimeout = (fn: () => void, ms: number): number => {
    const id = ++this.ids
    this.queue.push({ at: this.now + ms, fn, id })
    return id
  }
  clearTimeout = (id: number): void => { this.queue = this.queue.filter((t) => t.id !== id) }
  advance(ms: number): void {
    this.now += ms
    for (;;) {
      const due = this.queue.filter((t) => t.at <= this.now).sort((a, b) => a.at - b.at)[0]
      if (!due) return
      this.queue = this.queue.filter((t) => t !== due)
      due.fn()
    }
  }
}
