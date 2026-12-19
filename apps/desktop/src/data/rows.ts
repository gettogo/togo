// Small record builders shared by tests and the selectors' examples.

import type { Change, Conversation, Message, Request, Run } from "../seam/records";
import type { State } from "../seam/types";

export const T = "2026-12-16T10:00:00Z"

export const state = (phase: State["phase"] = "following"): State =>
  ({ phase, machine: "test", verifiedAt: T })

export const conv = (id: string, rest: Partial<Conversation> = {}): Conversation => ({
  kind: "conversation", id, rev: "1", projectId: "p1", updatedAt: T, title: id, agent: "pi",
  route: "terminal", generation: "g1", availability: "online", actions: [], ...rest,
})

export const msg = (id: string, position: string, rest: Partial<Message> = {}): Message => ({
  kind: "message", id, rev: "1", conversationId: "c1", at: T, position, author: "agent",
  state: "complete", body: `text ${id}`, ...rest,
} as Message)

// A message carried by reference or as a harness item instead of a body.
export const refMsg = (id: string, position: string, bodyRef: string, rest: Partial<Message> = {}): Message => {
  const { body: _, ...m } = msg(id, position, rest)
  return { ...m, bodyRef } as Message
}
export const itemMsg = (id: string, position: string, item: unknown, rest: Partial<Message> = {}): Message => {
  const { body: _, ...m } = msg(id, position, rest)
  return { ...m, item } as Message
}

export const req = (id: string, rest: Partial<Request> = {}): Request => ({
  kind: "request", id, rev: "1", conversationId: "c1", generation: "g1", runId: "u1",
  question: "Run it?", action: { kind: "command", target: "t", command: "make" },
  choices: [{ id: "allow", label: "Allow" }], state: "open", responseMode: "live", ...rest,
})

export const run = (id: string, rest: Partial<Run> = {}): Run => ({
  kind: "run", id, rev: "1", conversationId: "c1", generation: "g1", startedAt: T,
  endedAt: null, phase: "running", ...rest,
})

export const change = (id: string, path: string, rest: Partial<Change> = {}): Change => ({
  kind: "change", id, rev: "1", conversationId: "c1", runId: "u1", base: "b1", head: "worktree",
  path, patchRef: `${id}-patch`, ...rest,
})
