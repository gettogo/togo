// The sixteen project marks, drawn in a 29 by 25 box and filled with the
// current colour. Each has a colour for the dark window and one for the
// light window. The helper keeps a mark and a tint with each project and
// sends both; the tint names the mark whose colour pair it takes. The window
// never picks a mark or a colour itself: without both names it knows, it
// shows the neutral mark in the ink of the chrome.

import type { ProjectMark } from "./props";

export interface MarkShape {
  readonly name: string;
  readonly dark: string;
  readonly light: string;
  readonly d: string;
}

export const MARKS: readonly MarkShape[] = [
  { name: "atlas", dark: "#90b7ff", light: "#285aa6", d: "M2 21 12 2h5L7 21zM10 21l8.5-16L27 21h-6l-2.5-5-2.5 5z" },
  { name: "harbor", dark: "#84d5bf", light: "#127669", d: "M3 3h6v11H3zM12 7h6v7h-6zM21 3h5v11h-5zM1 16h27l-6 6H7z" },
  { name: "ledger", dark: "#e1b0fd", light: "#803e9e", d: "M3 8 15 2l12 6-12 6zM3 13l4-2 8 4 8-4 4 2-12 6zM3 18l4-2 8 4 8-4 4 2-12 6z" },
  { name: "meadow", dark: "#b1d987", light: "#477524", d: "M13 22C6 22 2 15 2 8c10 0 13 5 11 14M15 22C13 11 16 5 27 2c0 12-5 19-12 20" },
  { name: "portico", dark: "#f7a8bf", light: "#aa345a", d: "M3 22V11a11.5 10 0 0 1 23 0v11h-5V11a6.5 5.5 0 0 0-13 0v11zM11 22V11a3.5 3 0 0 1 7 0v11z" },
  { name: "brook", dark: "#85cffd", light: "#1467a1", d: "M2 8C9-2 19 11 27 3v5c-8 9-17-4-25 5zM2 17c8-10 17 3 25-5v5c-8 9-17-4-25 5z" },
  { name: "loom", dark: "#b2acff", light: "#5741b1", d: "M3 3h10v4H7v6H3zM16 3h10v10h-4V7h-6zM3 16h4v2h6v4H3zM22 16h4v6H16v-4h6zM10 10h9v5h-9z" },
  { name: "relay", dark: "#89e1d5", light: "#096c64", d: "M1 12 10 3h7l-9 9 9 10h-7zM28 12l-9 10h-7l9-10-9-9h7z" },
  { name: "quarry", dark: "#b3c6d8", light: "#435e78", d: "M2 11 11 2h12l-9 9zM2 14h12v9H2zM17 12l9-9v10l-9 10z" },
  { name: "petal", dark: "#f4a6da", light: "#9d3b83", d: "M13 11C0 13 0 1 7 1c5 0 6 5 6 10M16 11c0-13 11-12 11-6 0 5-5 6-11 6M16 14c13-2 13 10 6 10-5 0-6-5-6-10M13 14C13 27 2 26 2 20c0-5 5-6 11-6" },
  { name: "kite", dark: "#91b9fc", light: "#29589c", d: "M1 9 27 1 18 24l-5-10 9-9-12 7zM10 15l3 5-5 3z" },
  { name: "grove", dark: "#92d6a1", light: "#267743", d: "M14.5 0 26 12h-6l8 8H17v4h-5v-4H1l8-8H3z" },
  { name: "pulse", dark: "#dfa6fd", light: "#8547a7", d: "M1 10h4v6H1zM7 5h4v15H7zM13 1h4v23h-4zM19 8h4v10h-4zM25 11h3v4h-3z" },
  { name: "tide", dark: "#9dd7e6", light: "#196985", d: "M2 13a12.5 12 0 0 1 25 0h-5a7.5 7 0 0 0-15 0zM10 13a4.5 4.5 0 1 1 9 0zM1 16h27v3H1zM7 21h15v3H7z" },
  { name: "frame", dark: "#c4b6fc", light: "#6345af", d: "M2 3h25v19H2zM7 7v11h15V7zM9 16l5-6 3 3 3-2v5z" },
  { name: "swiftlet", dark: "#f5afc4", light: "#ad4365", d: "M1 2c7 0 13 4 15 9q4-6 12-5L15 19 5 24l4-9z" },
];

const byName = new Map(MARKS.map((m) => [m.name, m]));

/** A rounded square outline: the mark of a project the helper has not given one. */
export const NEUTRAL_D = "M5 3h19a3 3 0 0 1 3 3v13a3 3 0 0 1-3 3H5a3 3 0 0 1-3-3V6a3 3 0 0 1 3-3zm1 4v11h17V7z";

export interface MarkLook {
  readonly d: string;
  /** Null for the neutral mark, which takes the chrome's ink. */
  readonly colour: { readonly dark: string; readonly light: string } | null;
}

/** The shape and colour for what the helper sent; both names must be known. */
export function markLook(m: ProjectMark | null | undefined): MarkLook {
  const shape = m ? byName.get(m.mark) : undefined;
  const tint = m ? byName.get(m.tint) : undefined;
  if (!shape || !tint) return { d: NEUTRAL_D, colour: null };
  return { d: shape.d, colour: { dark: tint.dark, light: tint.light } };
}
