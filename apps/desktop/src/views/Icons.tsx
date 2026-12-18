import type { CSSProperties } from "react";
import { markLook } from "./marks";
import type { ProjectMark } from "./props";

// Drawn icons in one stroke weight, project marks and agent marks. All are
// decorative: the words beside each one carry the meaning, so screen readers
// skip them.

const paths = {
  search: "M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 0 1 15 0ZM16 16l5 5",
  side: "M4 4h16a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1M9 5v14",
  down: "M6 9l6 6 6-6",
  right: "M9 6l6 6-6 6",
  left: "M15 6l-6 6 6 6",
  check: "M4 12.5l5 5 11-12",
  x: "M6 6l12 12M18 6 6 18",
  copy: "M8 8h12v13H8zM4 16V3h12",
  diff: "M5 2h9l5 5v15H5zM9 16h6M12 6v6M9 9h6",
  file: "M6 2h8l5 5v15H6zM14 2v5h5",
  term: "M4 5l7 7-7 7M13 19h7",
  folder: "M3 6.5A1.5 1.5 0 0 1 4.5 5H9l2 2.5h8.5A1.5 1.5 0 0 1 21 9v9.5a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 18.5z",
  mac: "M3 4h18v13H3zM12 17v3M8 20h8",
  globe: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM3.5 9h17M3.5 15h17M12 3c-3 3.5-3 14.5 0 18M12 3c3 3.5 3 14.5 0 18",
  ask: "M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0ZM9.5 9.5a2.5 2.5 0 1 1 3.4 2.3c-.6.3-.9.8-.9 1.4v.6M12 17h.01",
  step: "M12 12h.01",
  hand: "M6 4h12v16H6zM9.5 8h5M9.5 12h5M9.5 16h3",
  enter: "M20 5v9H4m5-5-5 5 5 5",
} as const;

export type IconName = keyof typeof paths;

export function Icon({ name, className }: { name: IconName; className?: string | undefined }) {
  return (
    <svg className={className ? `ic ${className}` : "ic"} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <path d={paths[name]} strokeWidth={name === "step" ? 4 : undefined} />
    </svg>
  );
}

/** A project's mark in its colour, or the neutral mark when the helper sent none. */
export function PMark({ mark, className }: { mark: ProjectMark | null | undefined; className?: string | undefined }) {
  const look = markLook(mark);
  const style = look.colour ? ({ "--pd": look.colour.dark, "--pl": look.colour.light } as CSSProperties) : undefined;
  const cls = ["pmark", look.colour ? "" : "neutral", className ?? ""].filter(Boolean).join(" ");
  return (
    <svg className={cls} style={style} data-shape={look.colour ? mark?.mark : undefined} viewBox="0 0 29 25" fill="currentColor" aria-hidden="true" focusable="false">
      {/* Only the independent pieces of a mark separate. Relative moves
          and cutouts stay in their original even-odd path. */}
      {look.d.split(/(?=M)/).map((d, i) => <path key={i} d={d} fillRule="evenodd" />)}
    </svg>
  );
}

// Agents arrive as product names (see agentName in adapt.ts). Each known one
// has a small monochrome mark; any other shows its name alone.
const AGENT_MARKS: Record<string, string> = {
  OpenCode: "M3.5 5.5a2 2 0 0 1 2-2h13a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2zM8 10h8v6H8z",
  OMP: "M20.5 12a8.5 8.5 0 1 1-17 0 8.5 8.5 0 0 1 17 0ZM12 10.5a1.5 1.5 0 1 0 0 3 1.5 1.5 0 0 0 0-3",
  Pi: "M4 7h16M9 7v12M15 7v9q0 3 3 3",
  "Claude Code": "M12 3v18M3 12h18M5.6 5.6l12.8 12.8M18.4 5.6 5.6 18.4",
  Codex: "M12 2.5 20.5 7.2v9.6L12 21.5 3.5 16.8V7.2z",
};

export function AMark({ agent }: { agent: string }) {
  const d = AGENT_MARKS[agent];
  if (!d) return null;
  return (
    <svg className="amark" viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <path d={d} />
    </svg>
  );
}
