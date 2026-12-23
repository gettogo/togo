import type { Request } from "../seam/records";

type Action = Request["action"]

// Match the phone. A partial mask leaves readable text, a single marker
// does not. A screen preview can be answered but must be identified.
export function denyOnly(a: Action): boolean {
  if (!a.source) return false
  const text = a.command ?? a.target
  return a.source === "missing" || !!a.omittedBytes || !text || (a.redacted === true && text === "[redacted]")
}

export function inspectionNotes(a: Action): string[] {
  const notes: string[] = []
  if (a.source === "missing") notes.push("No request text supplied. Check the terminal.")
  if (a.source === "screen") notes.push("This preview comes from the terminal screen and may be incomplete.")
  if (a.omittedBytes) notes.push(`${a.omittedBytes} ${a.omittedBytes === 1 ? "byte" : "bytes"} not shown.`)
  if (a.redacted) notes.push("Some text is hidden.")
  if (denyOnly(a)) notes.push("Review the full request in the terminal before approving.")
  return notes
}
