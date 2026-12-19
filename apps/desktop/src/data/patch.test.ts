import { describe, expect, it } from "vitest";
import { parsePatch, rows } from "./patch";
import type { PatchLine } from "./patch";

const patch = (...lines: string[]): string => lines.join("\n") + "\n"
const brief = (l: PatchLine) => [l.kind, l.text, l.old ?? null, l.new ?? null]

const MODIFIED = patch(
  "diff --git a/src/app.ts b/src/app.ts",
  "index 422c2b7..33d5d3b 100644",
  "--- a/src/app.ts",
  "+++ b/src/app.ts",
  "@@ -10,4 +10,5 @@ export function start() {",
  " const a = 1",
  "-const b = 2",
  "+const b = 3",
  "+const c = 4",
  " ",
  " return a",
)

describe("parsePatch", () => {
  it("reads a modified file with its counts, section and line numbers", () => {
    const [f, ...rest] = parsePatch(MODIFIED)
    expect(rest).toEqual([])
    expect(f).toMatchObject({ path: "src/app.ts", state: "modified", add: 2, del: 1 })
    expect(f!.from).toBeUndefined()
    expect(f!.hunks).toHaveLength(1)
    expect(f!.hunks[0]).toMatchObject({
      header: "@@ -10,4 +10,5 @@", section: "export function start() {",
      oldStart: 10, oldCount: 4, newStart: 10, newCount: 5,
    })
    expect(f!.hunks[0]!.lines.map(brief)).toEqual([
      ["context", "const a = 1", 10, 10],
      ["del", "const b = 2", 11, null],
      ["add", "const b = 3", null, 11],
      ["add", "const c = 4", null, 12],
      ["context", "", 12, 13],
      ["context", "return a", 13, 14],
    ])
  })

  it("reads several files and several hunks", () => {
    const files = parsePatch(MODIFIED + patch(
      "diff --git a/b.txt b/b.txt",
      "index 1111111..2222222 100644",
      "--- a/b.txt",
      "+++ b/b.txt",
      "@@ -1,2 +1,2 @@",
      "-one",
      "+ONE",
      " two",
      "@@ -40,2 +40,3 @@ tail",
      " forty",
      "+new",
      " forty-one",
    ))
    expect(files.map((f) => [f.path, f.add, f.del, f.hunks.length])).toEqual([["src/app.ts", 2, 1, 1], ["b.txt", 2, 1, 2]])
    expect(files[1]!.hunks[0]!.section).toBeUndefined()
    expect(files[1]!.hunks[1]!.lines.map(brief)).toEqual([
      ["context", "forty", 40, 40], ["add", "new", null, 41], ["context", "forty-one", 41, 42],
    ])
  })

  it("takes omitted counts as one line", () => {
    const [f] = parsePatch(patch("diff --git a/x b/x", "--- a/x", "+++ b/x", "@@ -3 +3 @@", "-q", "+Q"))
    expect(f!.hunks[0]).toMatchObject({ header: "@@ -3 +3 @@", oldStart: 3, oldCount: 1, newStart: 3, newCount: 1 })
    expect(f!.hunks[0]!.lines.map(brief)).toEqual([["del", "q", 3, null], ["add", "Q", null, 3]])
  })

  it("reads added and deleted files with /dev/null sides", () => {
    const [added, deleted, empty] = parsePatch(patch(
      "diff --git a/new.txt b/new.txt",
      "new file mode 100644",
      "index 0000000..9daeafb",
      "--- /dev/null",
      "+++ b/new.txt",
      "@@ -0,0 +1,2 @@",
      "+first",
      "+second",
      "diff --git a/gone.txt b/gone.txt",
      "deleted file mode 100644",
      "index 9daeafb..0000000",
      "--- a/gone.txt",
      "+++ /dev/null",
      "@@ -1 +0,0 @@",
      "-only",
      "diff --git a/empty.txt b/empty.txt",
      "new file mode 100644",
      "index 0000000..e69de29",
    ))
    expect(added).toMatchObject({ path: "new.txt", state: "added", add: 2, del: 0 })
    expect(added!.hunks[0]!.lines.map(brief)).toEqual([["add", "first", null, 1], ["add", "second", null, 2]])
    expect(deleted).toMatchObject({ path: "gone.txt", state: "deleted", add: 0, del: 1 })
    expect(deleted!.hunks[0]!.lines.map(brief)).toEqual([["del", "only", 1, null]])
    expect(empty).toMatchObject({ path: "empty.txt", state: "added", hunks: [] })
  })

  it("tells a mode change apart from a change that also has one", () => {
    const [only, both] = parsePatch(patch(
      "diff --git a/run.sh b/run.sh",
      "old mode 100644",
      "new mode 100755",
      "diff --git a/build.sh b/build.sh",
      "old mode 100644",
      "new mode 100755",
      "index 1111111..2222222",
      "--- a/build.sh",
      "+++ b/build.sh",
      "@@ -1 +1 @@",
      "-a",
      "+b",
    ))
    expect(only).toEqual({ path: "run.sh", state: "mode", mode: true, add: 0, del: 0, hunks: [] })
    expect(both).toMatchObject({ path: "build.sh", state: "modified", add: 1, del: 1 })
  })

  it("reads renames with and without hunks", () => {
    const [plain, edited] = parsePatch(patch(
      "diff --git a/old.txt b/new name.txt",
      "similarity index 100%",
      "rename from old.txt",
      "rename to new name.txt",
      "diff --git a/lib/a.ts b/lib/b.ts",
      "similarity index 87%",
      "rename from lib/a.ts",
      "rename to lib/b.ts",
      "index 1111111..2222222 100644",
      "--- a/lib/a.ts",
      "+++ b/lib/b.ts",
      "@@ -2,2 +2,2 @@",
      " keep",
      "-was",
      "+is",
    ))
    expect(plain).toEqual({ path: "new name.txt", from: "old.txt", state: "renamed", add: 0, del: 0, hunks: [] })
    expect(edited).toMatchObject({ path: "lib/b.ts", from: "lib/a.ts", state: "renamed", add: 1, del: 1 })
    expect(edited!.hunks).toHaveLength(1)
  })

  it("marks binary files and skips a binary payload", () => {
    const files = parsePatch(patch(
      "diff --git a/bin.dat b/bin.dat",
      "index 8352675..1592e5c 100644",
      "Binary files a/bin.dat and b/bin.dat differ",
      "diff --git a/logo.png b/logo.png",
      "new file mode 100644",
      "index 0000000..1592e5c",
      "Binary files /dev/null and b/logo.png differ",
      "diff --git a/blob.bin b/blob.bin",
      "index 8352675d67aed6625ece79af41c27fdb4ee2e867..1592e5c60f1a460928916dc5681fee1a9bd10868 100644",
      "GIT binary patch",
      "literal 3",
      "KcmZQzWCj2L2ml2D",
      "",
      "literal 3",
      "KcmZQzWC8#H2LJ>B",
      "",
      "diff --git a/after.txt b/after.txt",
      "--- a/after.txt",
      "+++ b/after.txt",
      "@@ -1 +1 @@",
      "-a",
      "+b",
    ))
    expect(files.map((f) => [f.path, f.state, f.hunks.length])).toEqual([
      ["bin.dat", "binary", 0], ["logo.png", "binary", 0], ["blob.bin", "binary", 0], ["after.txt", "modified", 1],
    ])
    expect(files[2]).toMatchObject({ add: 0, del: 0 })
  })

  it("marks the line before a missing final newline", () => {
    const [f] = parsePatch(patch(
      "diff --git a/x b/x", "--- a/x", "+++ b/x",
      "@@ -1,2 +1,2 @@",
      " a",
      "-b",
      "\\ No newline at end of file",
      "+B",
      "\\ No newline at end of file",
    ))
    const lines = f!.hunks[0]!.lines
    expect(lines.map((l) => [l.kind, l.text, l.noNewline ?? false])).toEqual([
      ["context", "a", false], ["del", "b", true], ["add", "B", true],
    ])
    expect(f).toMatchObject({ add: 1, del: 1 })
  })

  it("reads paths with spaces, even ones that contain the separator", () => {
    const files = parsePatch(
      "diff --git a/my file.txt b/my file.txt\nindex 1..2 100644\n--- a/my file.txt\t\n+++ b/my file.txt\t\n@@ -1 +1 @@\n-a\n+b\n"
      + "diff --git a/a b/ b/c.txt b/a b/ b/c.txt\nold mode 100644\nnew mode 100755\n",
    )
    expect(files.map((f) => [f.path, f.state])).toEqual([["my file.txt", "modified"], ["a b/ b/c.txt", "mode"]])
  })

  it("decodes quoted paths", () => {
    const files = parsePatch(patch(
      'diff --git "a/caf\\303\\251.txt" "b/caf\\303\\251.txt"',
      "index 587be6b..975fbec 100644",
      '--- "a/caf\\303\\251.txt"',
      '+++ "b/caf\\303\\251.txt"',
      "@@ -1 +1 @@",
      "-x",
      "+y",
      'diff --git "a/tab\\tx.txt" "b/tab\\tx.txt"',
      "old mode 100644",
      "new mode 100755",
      'diff --git "a/\\346\\227\\245\\346\\234\\254 \\"q\\".txt" "b/say \\\\ \\360\\237\\230\\200.txt"',
      "similarity index 100%",
      'rename from "\\346\\227\\245\\346\\234\\254 \\"q\\".txt"',
      'rename to "say \\\\ \\360\\237\\230\\200.txt"',
      'diff --git a/plain.txt "b/caf\\303\\251 2.txt"',
      "old mode 100644",
      "new mode 100755",
    ))
    expect(files.map((f) => [f.path, f.from])).toEqual([
      ["café.txt", undefined],
      ["tab\tx.txt", undefined],
      ["say \\ \u{1F600}.txt", '日本 "q".txt'],
      ["café 2.txt", undefined],
    ])
  })

  it("keeps carriage returns out of the text", () => {
    const [f] = parsePatch(
      "diff --git a/crlf.txt b/crlf.txt\r\n--- a/crlf.txt\r\n+++ b/crlf.txt\r\n@@ -1,3 +1,3 @@ sec\r\n one\r\n \r\n-two\r\n+TWO\r\n",
    )
    expect(f).toMatchObject({ path: "crlf.txt", add: 1, del: 1 })
    expect(f!.hunks[0]!.section).toBe("sec")
    expect(f!.hunks[0]!.lines.map(brief)).toEqual([
      ["context", "one", 1, 1], ["context", "", 2, 2], ["del", "two", 3, null], ["add", "TWO", null, 3],
    ])
  })

  it("takes a completely empty line inside a hunk as empty context", () => {
    const [f] = parsePatch("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,3 +1,3 @@\n a\n\n-b\n+c\n")
    expect(f!.hunks[0]!.lines.map(brief)).toEqual([
      ["context", "a", 1, 1], ["context", "", 2, 2], ["del", "b", 3, null], ["add", "c", null, 3],
    ])
  })

  it("keeps tabs, leading spaces and very long lines as they are", () => {
    const long = "x".repeat(200_000)
    const [f] = parsePatch(patch(
      "diff --git a/x b/x", "--- a/x", "+++ b/x", "@@ -1,2 +1,3 @@", " \tindented\t", "-  two spaces", `+${long}`, "+\t",
    ))
    expect(f!.hunks[0]!.lines.map((l) => l.text)).toEqual(["\tindented\t", "  two spaces", long, "\t"])
  })

  it("reads text that ends without a newline", () => {
    const [f] = parsePatch("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b")
    expect(f!.hunks[0]!.lines.map(brief)).toEqual([["del", "a", 1, null], ["add", "b", null, 1]])
    expect(parsePatch("diff --git a/x b/x")).toEqual([{ path: "x", state: "modified", add: 0, del: 0, hunks: [] }])
  })

  it("keeps content that looks like a header as content", () => {
    const files = parsePatch(patch(
      "diff --git a/notes.md b/notes.md",
      "--- a/notes.md",
      "+++ b/notes.md",
      "@@ -1,5 +1,6 @@",
      " diff --git a/fake b/fake",
      "--- a/fake",
      "+++ b/fake",
      "-@@ -1 +1 @@",
      "+@@ -9,9 +9,9 @@ nope",
      "+diff --git a/other b/other",
      " @@ -1,2 +1,2 @@",
      "",
      " --- a/x",
      "@@ -20 +21 @@",
      "--- a/fake",
      "+++ b/fake",
      "diff --git a/real.txt b/real.txt",
      "--- a/real.txt",
      "+++ b/real.txt",
      "@@ -1 +1 @@",
      "-a",
      "+b",
    ))
    expect(files.map((f) => [f.path, f.add, f.del, f.hunks.length])).toEqual([["notes.md", 4, 3, 2], ["real.txt", 1, 1, 1]])
    expect(files[0]!.hunks[0]!.lines.map(brief)).toEqual([
      ["context", "diff --git a/fake b/fake", 1, 1],
      ["del", "-- a/fake", 2, null],
      ["add", "++ b/fake", null, 2],
      ["del", "@@ -1 +1 @@", 3, null],
      ["add", "@@ -9,9 +9,9 @@ nope", null, 3],
      ["add", "diff --git a/other b/other", null, 4],
      ["context", "@@ -1,2 +1,2 @@", 4, 5],
      ["context", "", 5, 6],
    ])
    // The hunk's counts were used up one line early, so the next line is not its content.
    expect(files[0]!.hunks[1]!.lines.map(brief)).toEqual([["del", "-- a/fake", 20, null], ["add", "++ b/fake", null, 21]])
  })

  it("gives what was read when a patch is cut short", () => {
    const [cut] = parsePatch("diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,4 +1,4 @@\n a\n-b")
    expect(cut).toMatchObject({ path: "x", add: 0, del: 1 })
    expect(cut!.hunks[0]!.lines.map(brief)).toEqual([["context", "a", 1, 1], ["del", "b", 2, null]])

    // A hunk that stops early gives way to the file after it.
    const files = parsePatch(patch(
      "diff --git a/x b/x", "--- a/x", "+++ b/x", "@@ -1,9 +1,9 @@", " a", "+b",
      "diff --git a/y b/y", "--- a/y", "+++ b/y", "@@ -1 +1 @@", "-c", "+d",
    ))
    expect(files.map((f) => [f.path, f.add, f.del])).toEqual([["x", 1, 0], ["y", 1, 1]])
  })

  it("skips what it cannot read without throwing", () => {
    const files = parsePatch(patch(
      "warning: something before the patch",
      "diff --git a/x b/x",
      "--- a/x",
      "+++ b/x",
      "@@ nonsense @@",
      "+ignored",
      "@@ -1 +1 @@",
      "-a",
      "+b",
      "@@ -5,2 +5,2 @@",
      " e",
      "?what",
      "diff --git",
      "diff --git \"a/unclosed",
      "@@ -1 +1 @@",
    ))
    expect(files.map((f) => [f.path, f.add, f.del, f.hunks.map((h) => h.lines.length)])).toEqual([
      ["x", 1, 1, [1 + 1, 1]], ["unclosed", 0, 0, [0]],
    ])
  })

  it("gives nothing for text that is not a patch", () => {
    for (const text of ["", "\n\n", "hello", "--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n", "@@ -1 +1 @@\n+a\n", "\\ No newline at end of file", "diff --git \n", "\u0000￿\ud800"]) {
      expect(parsePatch(text)).toEqual([])
    }
    for (const text of [undefined, null, 7, {}]) expect(parsePatch(text as unknown as string)).toEqual([])
  })
})

describe("rows", () => {
  it("lays a file out as hunk headers and lines", () => {
    const [f] = parsePatch(patch(
      "diff --git a/x b/x", "--- a/x", "+++ b/x",
      "@@ -1,2 +1,2 @@ top", " a", "-b", "+B", "\\ No newline at end of file",
      "@@ -9 +9,2 @@", " z", "+y",
    ))
    expect(rows(f!)).toEqual([
      { kind: "hunk", hunk: 0, header: "@@ -1,2 +1,2 @@", section: "top" },
      { kind: "context", hunk: 0, text: "a", old: 1, new: 1 },
      { kind: "del", hunk: 0, text: "b", old: 2 },
      { kind: "add", hunk: 0, text: "B", new: 2, noNewline: true },
      { kind: "hunk", hunk: 1, header: "@@ -9 +9,2 @@" },
      { kind: "context", hunk: 1, text: "z", old: 9, new: 9 },
      { kind: "add", hunk: 1, text: "y", new: 10 },
    ])
    expect(rows({ path: "run.sh", state: "mode", add: 0, del: 0, hunks: [] })).toEqual([])
  })
})

describe("a large change", () => {
  it("reads 5,000 lines quickly with the right counts and numbers", () => {
    // Groups of four: context, del, add, context. Each group covers three
    // old and three new lines.
    const total = 5000, groups = total / 4
    const body: string[] = []
    for (let g = 0; g < groups; g++) body.push(` keep ${g}`, `-old ${g}`, `+new ${g}`, ` tail ${g}`)
    const text = patch(
      "diff --git a/big.txt b/big.txt", "index 1111111..2222222 100644", "--- a/big.txt", "+++ b/big.txt",
      `@@ -1,${groups * 3} +1,${groups * 3} @@ big`, ...body,
    ) + MODIFIED

    const started = performance.now()
    const files = parsePatch(text)
    const flat = rows(files[0]!)
    const took = performance.now() - started

    expect(files.map((f) => f.path)).toEqual(["big.txt", "src/app.ts"])
    const f = files[0]!
    expect(f).toMatchObject({ state: "modified", add: groups, del: groups })
    expect(f.hunks).toHaveLength(1)
    const lines = f.hunks[0]!.lines
    expect(lines).toHaveLength(total)
    expect(flat).toHaveLength(total + 1)
    expect(lines.slice(0, 4).map(brief)).toEqual([
      ["context", "keep 0", 1, 1], ["del", "old 0", 2, null], ["add", "new 0", null, 2], ["context", "tail 0", 3, 3],
    ])
    const mid = groups / 2
    expect(lines.slice(mid * 4, mid * 4 + 4).map(brief)).toEqual([
      ["context", `keep ${mid}`, mid * 3 + 1, mid * 3 + 1], ["del", `old ${mid}`, mid * 3 + 2, null],
      ["add", `new ${mid}`, null, mid * 3 + 2], ["context", `tail ${mid}`, mid * 3 + 3, mid * 3 + 3],
    ])
    expect(brief(lines[total - 1]!)).toEqual(["context", `tail ${groups - 1}`, groups * 3, groups * 3])
    expect(brief(lines[total - 2]!)).toEqual(["add", `new ${groups - 1}`, null, groups * 3 - 1])
    expect(flat[total]).toEqual({ hunk: 0, kind: "context", text: `tail ${groups - 1}`, old: groups * 3, new: groups * 3 })
    expect(took).toBeLessThan(250)
  })
})

describe("a rename that also changes the permissions", () => {
  it("keeps both", () => {
    const [f] = parsePatch("diff --git a/old.sh b/new.sh\nold mode 100644\nnew mode 100755\nsimilarity index 100%\nrename from old.sh\nrename to new.sh\n")
    expect(f).toMatchObject({ path: "new.sh", from: "old.sh", state: "renamed", mode: true })
  })
})
