// The reading position, kept as a message ID and a pixel offset rather than a
// scroll value: older pages, a narrower window or a fresh copy after a
// reconnect all move scrollTop, but the line someone was reading stays put.

export interface Box {
  readonly id: string;
  /** Top edge inside the scrolled content, in pixels. */
  readonly top: number;
  readonly height: number;
}

export interface Anchor {
  readonly id: string;
  /** Distance from the top of the viewport to the top of that message. */
  readonly offset: number;
}

/** Slack that still counts as "at the bottom", so a pixel of rounding does not stop following. */
export const BOTTOM_SLACK = 24;

/** Boxes read one at a time, so a long line is measured only where the search looks. */
export interface Boxes {
  readonly length: number;
  at(i: number): Box | undefined;
}

/** The first message whose lower edge is still below the top of the viewport. */
export function capture(boxes: Boxes, scrollTop: number): Anchor | null {
  let lo = 0;
  let hi = boxes.length - 1;
  let found = -1;
  // Boxes come in document order, so their lower edges only grow.
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const b = boxes.at(mid)!;
    if (b.top + b.height > scrollTop) {
      found = mid;
      hi = mid - 1;
    } else {
      lo = mid + 1;
    }
  }
  if (found < 0) return null;
  const b = boxes.at(found)!;
  return { id: b.id, offset: b.top - scrollTop };
}

/** The scrollTop that puts the anchored message back where it was, or null when it is gone. */
export function restore(anchor: Anchor, boxes: readonly Box[]): number | null {
  const b = boxes.find((x) => x.id === anchor.id);
  return b ? Math.max(0, b.top - anchor.offset) : null;
}

export function atBottom(scrollTop: number, clientHeight: number, scrollHeight: number): boolean {
  return scrollHeight - (scrollTop + clientHeight) <= BOTTOM_SLACK;
}

/** What the end of the line looks like; a change here while reading higher up means "New messages". */
export interface Tail {
  readonly id: string;
  readonly rev: string;
  readonly length: number;
}

export function tailOf(items: readonly { id: string; rev?: string; text?: string }[]): Tail | null {
  const last = items[items.length - 1];
  return last ? { id: last.id, rev: last.rev ?? "", length: last.text?.length ?? 0 } : null;
}

/** True when something new arrived at the end; older pages arriving at the top do not count. */
export function grewAtEnd(before: Tail | null, after: Tail | null): boolean {
  if (!before || !after) return false;
  return before.id !== after.id || before.rev !== after.rev || before.length !== after.length;
}

/** Where to scroll after anything changed: the end while following, else back to the anchor. */
export function placement(following: boolean, anchor: Anchor | null, boxes: readonly Box[], clientHeight: number, scrollHeight: number): number | null {
  if (following) return Math.max(0, scrollHeight - clientHeight);
  return anchor ? restore(anchor, boxes) : null;
}
