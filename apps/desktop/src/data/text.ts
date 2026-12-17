// The growing text of a message: an inline body, assistant or thinking text in
// a harness item, or a body read by reference.

import type { Message } from "../seam/records";
import type { Body, Stored } from "./view";

export const isMessage = (r: Stored | undefined): r is Message => r?.kind === "message"

// The text growth would extend, or null when the window lacks the complete base.
export function baseText(m: Message, body: Body | undefined): string | null {
  if (body && body.state !== "ready") return null
  if (m.body !== undefined) return m.body
  if (m.item?.kind === "assistant") return m.item.assistant.text
  if (m.item?.kind === "thinking") return m.item.thinking.text
  if (m.bodyRef !== undefined && body?.state === "ready" && body.rev === m.rev) return body.text
  return null
}

// The message with its growing text set to text at revision rev. A message
// read by reference keeps its text in the bodies map instead.
export function withText(m: Message, rev: string, text: string): Message {
  if (m.body !== undefined) return { ...m, rev, body: text }
  if (m.item?.kind === "assistant") return { ...m, rev, item: { ...m.item, assistant: { ...m.item.assistant, text } } } as Message
  if (m.item?.kind === "thinking") return { ...m, rev, item: { ...m.item, thinking: { ...m.item.thinking, text } } } as Message
  return { ...m, rev }
}

// Whether a body read can repair this message in place.
export const growable = (m: Message): boolean =>
  m.body !== undefined || m.item?.kind === "assistant" || m.item?.kind === "thinking" || m.bodyRef !== undefined

// Positions are decimal strings up to 2^63 - 1; compare them exactly.
export function byPosition(a: Message, b: Message): number {
  const x = BigInt(a.position), y = BigInt(b.position)
  return x < y ? -1 : x > y ? 1 : 0
}
