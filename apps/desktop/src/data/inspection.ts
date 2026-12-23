import type { Request } from "../seam/records";

type Action = Request["action"]

// A single marker withdraws every answer, including Deny. A partial
// mask still leaves readable text, which the person can inspect.
export function hiddenTarget(a: Action): boolean {
  return a.redacted === true && (a.command || a.target) === "[redacted]"
}

export function denyOnly(a: Action): boolean {
  if (!a.source) return false
  const text = a.command ?? a.target
  return a.source === "missing" || !!a.omittedBytes || !text
}

export function inspectionNotes(a: Action): string[] {
  if (hiddenTarget(a)) return ["The entire request is hidden. Check the terminal."]
  const notes: string[] = []
  if (a.source === "missing") notes.push("No request text supplied. Check the terminal.")
  if (a.source === "screen") notes.push("This preview comes from the terminal screen and may be incomplete.")
  if (a.omittedBytes) notes.push(`${a.omittedBytes} ${a.omittedBytes === 1 ? "byte" : "bytes"} not shown.`)
  if (a.redacted) notes.push("Some text is hidden.")
  if (denyOnly(a)) notes.push("Review the full request in the terminal before approving.")
  return notes
}
