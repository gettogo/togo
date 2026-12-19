// A unified diff, as `git diff` prints it, read into files, hunks and lines.
// Content is data: a hunk ends when its declared counts are used up, never
// because a line looks like a header.

export type PatchLine = { kind: "context" | "add" | "del"; text: string; old?: number; new?: number; noNewline?: boolean }
export type Hunk = {
  header: string; oldStart: number; oldCount: number; newStart: number; newCount: number
  section?: string; lines: PatchLine[]
}
export type FileState = "modified" | "added" | "deleted" | "renamed" | "binary" | "mode"
// `mode` is set when the permissions changed, whatever else did.
export type FilePatch = { path: string; from?: string; state: FileState; mode?: boolean; add: number; del: number; hunks: Hunk[] }

// One row per hunk header and per line, for a list that draws only what shows.
export type Row = { kind: "hunk"; hunk: number; header: string; section?: string } | ({ hunk: number } & PatchLine)

// What the header lines of one file said, until its path and state are settled.
type Draft = {
  file: FilePatch
  a?: string; b?: string; minus?: string; plus?: string; from?: string; to?: string
  added: boolean; deleted: boolean; renamed: boolean; binary: boolean; mode: boolean
}

const HUNK = /^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(?: (.*))?$/
const NOWHERE = "/dev/null"
const ESCAPES: Record<string, number> = { a: 7, b: 8, t: 9, n: 10, v: 11, f: 12, r: 13, '"': 34, "\\": 92 }
const utf8 = new TextDecoder()

/** Reads a patch of any number of files. Never throws: a broken patch gives what was read before the break. */
export function parsePatch(text: string): FilePatch[] {
  const files: FilePatch[] = []
  if (typeof text !== "string") return files
  let cur: Draft | null = null
  // The hunk still owed lines, and how many on each side.
  let hunk: Hunk | null = null
  let oldLeft = 0, newLeft = 0, oldNo = 0, newNo = 0
  let last: PatchLine | null = null
  let payload = false

  const close = () => {
    if (cur && settle(cur)) files.push(cur.file)
    cur = null; hunk = null; last = null; payload = false
  }

  const size = text.length
  let pos = 0
  while (pos < size) {
    let end = text.indexOf("\n", pos)
    if (end === -1) end = size
    const line = text.slice(pos, end > pos && text.charCodeAt(end - 1) === 13 ? end - 1 : end)
    pos = end + 1
    const c = line.length ? line.charCodeAt(0) : 0

    if (hunk && cur) {
      if (c === 92) { if (last) last.noNewline = true; continue }
      let l: PatchLine | null = null
      // A context line that lost its only character, the leading space, is still context.
      if ((c === 32 || c === 0) && oldLeft > 0 && newLeft > 0) {
        l = { kind: "context", text: line.slice(1), old: oldNo++, new: newNo++ }
        oldLeft--; newLeft--
      } else if (c === 45 && oldLeft > 0) {
        l = { kind: "del", text: line.slice(1), old: oldNo++ }
        oldLeft--; cur.file.del++
      } else if (c === 43 && newLeft > 0) {
        l = { kind: "add", text: line.slice(1), new: newNo++ }
        newLeft--; cur.file.add++
      }
      if (l) {
        hunk.lines.push(l)
        last = l
        if (oldLeft === 0 && newLeft === 0) hunk = null
        continue
      }
      // The hunk was cut short; this line belongs to whatever follows it.
      hunk = null
    }

    if (c === 100 && line.startsWith("diff --git ")) {
      close()
      const [a, b] = gitNames(line.slice(11))
      cur = { file: { path: "", state: "modified", add: 0, del: 0, hunks: [] }, added: false, deleted: false, renamed: false, binary: false, mode: false }
      if (a !== undefined) cur.a = a
      if (b !== undefined) cur.b = b
      continue
    }
    if (!cur || payload) continue
    if (c === 92) { if (last) last.noNewline = true; continue }
    if (c === 64) {
      const m = HUNK.exec(line)
      if (!m) continue
      const oldCount = m[2] === undefined ? 1 : Number(m[2]), newCount = m[4] === undefined ? 1 : Number(m[4])
      const next: Hunk = {
        header: m[5] === undefined ? line : line.slice(0, line.length - m[5].length - 1),
        oldStart: Number(m[1]), oldCount, newStart: Number(m[3]), newCount, lines: [],
      }
      if (m[5]) next.section = m[5]
      cur.file.hunks.push(next)
      last = null
      oldLeft = oldCount; newLeft = newCount; oldNo = next.oldStart; newNo = next.newStart
      hunk = oldLeft > 0 || newLeft > 0 ? next : null
      continue
    }
    if (cur.file.hunks.length === 0) payload = header(cur, line)
  }
  close()
  return files
}

/** The file as flat rows: each hunk's header, then its lines. */
export function rows(file: FilePatch): Row[] {
  const out: Row[] = []
  for (let h = 0; h < file.hunks.length; h++) {
    const hunk = file.hunks[h]!
    out.push(hunk.section === undefined
      ? { kind: "hunk", hunk: h, header: hunk.header }
      : { kind: "hunk", hunk: h, header: hunk.header, section: hunk.section })
    for (const l of hunk.lines) out.push({ hunk: h, ...l })
  }
  return out
}

// Takes one line from the part between `diff --git` and the first hunk.
// True when a binary payload follows, which runs to the next file.
function header(d: Draft, line: string): boolean {
  if (line.startsWith("--- ")) d.minus = side(line.slice(4), "a/")
  else if (line.startsWith("+++ ")) d.plus = side(line.slice(4), "b/")
  else if (line.startsWith("new file mode ")) d.added = true
  else if (line.startsWith("deleted file mode ")) d.deleted = true
  else if (line.startsWith("old mode ") || line.startsWith("new mode ")) d.mode = true
  else if (line.startsWith("rename from ")) { d.from = name(line.slice(12)); d.renamed = true }
  else if (line.startsWith("rename to ")) { d.to = name(line.slice(10)); d.renamed = true }
  // A copy leaves the original in place, so the new file counts as added.
  else if (line.startsWith("copy from ")) { d.from = name(line.slice(10)); d.added = true }
  else if (line.startsWith("copy to ")) d.to = name(line.slice(8))
  else if (line.startsWith("Binary files ")) d.binary = true
  else if (line === "GIT binary patch") { d.binary = true; return true }
  return false
}

// Picks the path and the state once every header line is in. False when the
// header named no file at all.
function settle(d: Draft): boolean {
  const f = d.file
  const path = d.to ?? real(d.plus) ?? real(d.minus) ?? d.b ?? d.a
  if (!path) return false
  f.path = path
  if (d.mode) f.mode = true
  if (d.from !== undefined && d.from !== path) f.from = d.from
  f.state = d.binary ? "binary" : d.added ? "added" : d.deleted ? "deleted" : d.renamed ? "renamed"
    : d.mode && f.hunks.length === 0 ? "mode" : "modified"
  return true
}

const real = (p: string | undefined): string | undefined => p === undefined || p === NOWHERE ? undefined : p
const strip = (p: string, prefix: string): string => p.startsWith(prefix) ? p.slice(prefix.length) : p
const name = (v: string): string => v.charCodeAt(0) === 34 ? unquote(v, 0).text : v

// The name on a `---` or `+++` line. Git ends a name that has spaces with a tab.
function side(v: string, prefix: string): string {
  if (v.charCodeAt(0) === 34) return strip(unquote(v, 0).text, prefix)
  const p = v.endsWith("\t") ? v.slice(0, -1) : v
  return p === NOWHERE ? p : strip(p, prefix)
}

// Both names from the `diff --git` line. Only needed when no other header
// line names the file: mode changes, binary files and empty files.
function gitNames(rest: string): [string | undefined, string | undefined] {
  if (rest.charCodeAt(0) === 34) {
    const q = unquote(rest, 0)
    const b = rest.slice(q.end + 1)
    return [strip(q.text, "a/"), b ? strip(name(b), "b/") : undefined]
  }
  const q = rest.endsWith('"') ? rest.indexOf(' "') : -1
  if (q !== -1) return [strip(rest.slice(0, q), "a/"), strip(unquote(rest, q + 1).text, "b/")]
  // An unchanged name appears twice, which settles names with spaces in them.
  const half = (rest.length - 1) / 2
  if (Number.isInteger(half) && rest.startsWith("a/") && rest.startsWith(" b/", half) && rest.slice(2, half) === rest.slice(half + 3)) {
    const p = rest.slice(2, half)
    return [p, p]
  }
  const cut = rest.indexOf(" b/")
  if (cut === -1 || !rest.startsWith("a/")) return [undefined, undefined]
  return [rest.slice(2, cut), rest.slice(cut + 3)]
}

// A name git put in double quotes, starting at the quote: C escapes, and
// octal escapes that spell out UTF-8 bytes. `end` is just past the closing quote.
function unquote(s: string, at: number): { text: string; end: number } {
  let out = "", bytes: number[] = [], i = at + 1
  const flush = () => {
    if (bytes.length === 0) return
    out += utf8.decode(new Uint8Array(bytes))
    bytes = []
  }
  while (i < s.length) {
    const ch = s[i++]!
    if (ch === '"') break
    if (ch !== "\\") { flush(); out += ch; continue }
    const next = s[i]
    if (next === undefined) break
    if (next >= "0" && next <= "7") {
      let v = 0
      for (let k = 0; k < 3 && i < s.length && s[i]! >= "0" && s[i]! <= "7"; k++) v = v * 8 + s.charCodeAt(i++) - 48
      bytes.push(v & 255)
      continue
    }
    i++
    const code = ESCAPES[next]
    if (code !== undefined) bytes.push(code)
    else { flush(); out += next }
  }
  flush()
  return { text: out, end: i }
}
