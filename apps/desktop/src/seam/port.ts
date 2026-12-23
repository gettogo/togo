// What a window can ask of the native side. Every call resolves with a
// Reply; the contract's errors are replies. A rejected call means the bridge
// itself failed, which the store treats like a broken channel.

import type { Ask, Event, Reply } from "./types";

// Omit the operation from each variant so scalar and form answers stay distinct.
type Without<O extends Ask["op"], A = Ask> = A extends { op: O } ? Omit<A, "op"> : never
export type AckAsk = Without<"ack">
export type OlderAsk = Without<"older">
export type BodyAsk = Without<"body">
export type PatchAsk = Without<"patch">
export type DraftAsk = Without<"draft">
export type AnswerAsk = Without<"answer">

export interface Port {
  // Opens a fresh stream. Events can arrive before the reply names it.
  subscribe(listener: (event: Event) => void): Promise<Reply>
  ack(ask: AckAsk): Promise<Reply>
  older(ask: OlderAsk): Promise<Reply>
  body(ask: BodyAsk): Promise<Reply>
  patch(ask: PatchAsk): Promise<Reply>
  draft(ask: DraftAsk): Promise<Reply>
  answer(ask: AnswerAsk): Promise<Reply>
}

// Command names agreed with the native side. Subscribe takes the channel as
// `channel`; the others take the ask without op as `ask`.
export const COMMANDS = {
  subscribe: "workspace_subscribe",
  ack: "workspace_ack",
  older: "workspace_older",
  body: "workspace_body",
  patch: "workspace_patch",
  draft: "workspace_draft",
  answer: "workspace_answer",
} as const

// Same test as the Tauri API's isTauri, without loading it.
export const inTauri = (): boolean => Boolean((globalThis as { isTauri?: unknown }).isTauri)

// The Tauri module is loaded only inside the app, so the browser preview and
// the tests never touch the native bridge.
export async function nativePort(): Promise<Port | null> {
  if (!inTauri()) return null
  const { tauriPort } = await import("./tauri")
  return tauriPort()
}
