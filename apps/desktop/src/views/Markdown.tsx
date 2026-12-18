import { Fragment, type ReactNode } from "react";

// The part of Markdown agents write: paragraphs, headings, lists, quotes,
// code blocks, inline code, emphasis and links. Everything becomes React
// elements from plain strings; no markup from a record ever reaches the
// page as HTML. A link is shown as its words with its address beside it,
// never as something to follow: the window opens nothing. Anything else
// stays the text it was. A code block still being written ends where the
// text ends.

export type Block =
  | { readonly kind: "p"; readonly text: string }
  | { readonly kind: "h"; readonly text: string }
  | { readonly kind: "quote"; readonly text: string }
  | { readonly kind: "code"; readonly lang: string; readonly text: string }
  | { readonly kind: "list"; readonly ordered: boolean; readonly start: number; readonly items: readonly string[] };

const FENCE = /^ {0,3}(`{3,}|~{3,})\s*([\w+-]*)/;
const BULLET = /^ {0,3}[-*+]\s+(.*)$/;
const NUMBER = /^ {0,3}(\d{1,9})[.)]\s+(.*)$/;
// A closing run of # counts only after a space, so "C#" keeps its sign.
const HEADING = /^ {0,3}#{1,6}\s+(.*?)(?:\s+#+)?\s*$/;
const QUOTE = /^ {0,3}>\s?(.*)$/;

export function blocks(src: string): Block[] {
  const lines = src.replace(/\r\n?/g, "\n").split("\n");
  const out: Block[] = [];
  let para: string[] = [];
  const flush = () => { if (para.length) out.push({ kind: "p", text: para.join("\n") }); para = []; };
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i]!;
    const fence = FENCE.exec(line);
    if (fence) {
      flush();
      const mark = fence[1]!;
      // Only a line of the same marks, at least as many and nothing after them, closes the block.
      const close = new RegExp(`^ {0,3}${mark[0] === "`" ? "`" : "~"}{${mark.length},}\\s*$`);
      const body: string[] = [];
      for (i++; i < lines.length && !close.test(lines[i]!); i++) body.push(lines[i]!);
      out.push({ kind: "code", lang: fence[2] ?? "", text: body.join("\n") });
      continue;
    }
    const bullet = BULLET.exec(line);
    const number = bullet ? null : NUMBER.exec(line);
    if (bullet || number) {
      flush();
      const ordered = !!number;
      const items: string[] = [];
      let start = number ? Number(number[1]) : 1;
      for (; i < lines.length; i++) {
        const b = BULLET.exec(lines[i]!);
        const n = NUMBER.exec(lines[i]!);
        const m = ordered ? n : b;
        if (m) { items.push(ordered ? m[2]! : m[1]!); continue; }
        // A line indented under an item belongs to it.
        if (items.length && /^\s{2,}\S/.test(lines[i]!)) { items[items.length - 1] += `\n${lines[i]!.trim()}`; continue; }
        break;
      }
      i--;
      if (!Number.isSafeInteger(start)) start = 1;
      out.push({ kind: "list", ordered, start, items });
      continue;
    }
    const heading = HEADING.exec(line);
    if (heading) { flush(); out.push({ kind: "h", text: heading[1]! }); continue; }
    const quote = QUOTE.exec(line);
    if (quote) {
      flush();
      const body = [quote[1]!];
      for (i++; i < lines.length && QUOTE.test(lines[i]!); i++) body.push(QUOTE.exec(lines[i]!)![1]!);
      i--;
      out.push({ kind: "quote", text: body.join("\n") });
      continue;
    }
    if (line.trim() === "") { flush(); continue; }
    para.push(line);
  }
  flush();
  return out;
}

// Inline marks, earliest first: code (nothing inside it is read), links,
// strong, emphasis. Emphasis needs a letter right inside its marks, so
// 2 * 3 and snake_case_names stay as they are.
const INLINE = /(`+)([^`]|[^`][\s\S]*?[^`])\1(?!`)|\[([^\]\n]+)\]\(([^)\s]+)\)|\*\*(?=\S)([\s\S]+?)(?<=\S)\*\*|__(?=\S)([\s\S]+?)(?<=\S)__|(?<![\w*])\*(?=[^\s*])([^*\n]+?)(?<=[^\s*])\*(?![\w*])|(?<![\w_])_(?=[^\s_])([^_\n]+?)(?<=[^\s_])_(?![\w_])/g;

export function inline(text: string, key = "i"): ReactNode[] {
  const out: ReactNode[] = [];
  let at = 0;
  let n = 0;
  INLINE.lastIndex = 0;
  for (let m = INLINE.exec(text); m; m = INLINE.exec(text)) {
    if (m.index > at) out.push(text.slice(at, m.index));
    const k = `${key}-${n++}`;
    if (m[2] !== undefined) out.push(<code key={k}>{m[2].replace(/^ (.*) $/, "$1")}</code>);
    else if (m[3] !== undefined) out.push(<span key={k} className="link" title={m[4]}>{inline(m[3], k)}<span className="sr"> ({m[4]})</span></span>);
    else if (m[5] !== undefined || m[6] !== undefined) out.push(<strong key={k}>{inline((m[5] ?? m[6])!, k)}</strong>);
    else out.push(<em key={k}>{inline((m[7] ?? m[8])!, k)}</em>);
    at = m.index + m[0].length;
    INLINE.lastIndex = at;
  }
  if (at < text.length) out.push(text.slice(at));
  return out;
}

export function Markdown({ text }: { text: string }) {
  return (
    <>
      {blocks(text).map((b, i) => {
        switch (b.kind) {
          case "p": return <p key={i}>{inline(b.text, `p${i}`)}</p>;
          case "h": return <p key={i} className="mh">{inline(b.text, `h${i}`)}</p>;
          case "quote": return <blockquote key={i}>{inline(b.text, `q${i}`)}</blockquote>;
          case "code": return <pre key={i} className="mcode" tabIndex={0} aria-label={b.lang ? `Code, ${b.lang}` : "Code"}><code>{b.text}</code></pre>;
          case "list": {
            const items = b.items.map((t, j) => <li key={j}>{inline(t, `l${i}-${j}`)}</li>);
            return b.ordered
              ? <ol key={i} className="mlist" start={b.start}>{items}</ol>
              : <ul key={i} className="mlist">{items}</ul>;
          }
        }
        return <Fragment key={i} />;
      })}
    </>
  );
}
