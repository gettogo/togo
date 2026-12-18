import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { atBottom, capture, grewAtEnd, placement, type Anchor, type Box, type Tail } from "./anchor";

// Where each conversation was being read, for as long as the window is open,
// so switching jobs or between Split and Focus comes back to the same line.
const remembered = new Map<string, { anchor: Anchor | null; following: boolean }>();

/** Where a conversation was last read, if anywhere: the window draws back to it. */
export function rememberedAnchor(key: string): string | null {
  const r = remembered.get(key);
  return r && !r.following ? r.anchor?.id ?? null : null;
}

/** Forget every remembered position; tests use it. */
export function forgetReadingPositions(): void {
  remembered.clear();
}

/** The key a position is kept under: the host and epoch, then the conversation. */
export const positionKey = (scope: string, conversationId: string): string => `${scope}\u0000${conversationId}`;

/** Forget the positions of every other host and epoch. */
export function keepReadingPositions(scope: string): void {
  for (const k of remembered.keys()) if (!k.startsWith(`${scope}\u0000`)) remembered.delete(k);
}

const boxOf = (el: HTMLElement): Box => ({ id: el.dataset.anchor!, top: el.offsetTop, height: el.offsetHeight });

/** The stops in order. Kept between scrolls of the same line; read again whenever the line changed. */
function stopsOf(content: HTMLElement, kept: HTMLElement[]): HTMLElement[] {
  const first = kept[0];
  const last = kept[kept.length - 1];
  const count = content.querySelector(".line")?.childElementCount;
  if (kept.length && first!.isConnected && last!.isConnected && (count === undefined || count === kept.length)) return kept;
  return [...content.querySelectorAll<HTMLElement>("[data-anchor]")];
}

export interface ReadingPosition {
  /** Something new arrived below while the reader was higher up. */
  readonly unseen: boolean;
  /** True while the view sticks to the newest text. */
  readonly following: boolean;
  readonly jumpToEnd: () => void;
}

/**
 * Keeps the top visible message and its offset through older pages, resizes
 * and fresh copies; follows new text only when the reader is at the bottom.
 */
export function useReadingPosition(
  scroller: RefObject<HTMLElement | null>,
  content: RefObject<HTMLElement | null>,
  /** Where the position is kept: positionKey of the scope and the conversation. */
  rememberAs: string,
  tail: Tail | null,
  version: unknown,
  /** When the anchored message is gone, the message that now stands in its place. */
  refind?: (id: string) => string | null,
): ReadingPosition {
  const refindRef = useRef(refind);
  refindRef.current = refind;
  const state = useRef({ anchor: null as Anchor | null, following: true, tail: null as Tail | null, stops: [] as HTMLElement[] });
  const [unseen, setUnseen] = useState(false);
  const [following, setFollowing] = useState(true);

  const place = useCallback(() => {
    const s = scroller.current;
    const c = content.current;
    if (!s || !c) return;
    const st = state.current;
    st.stops = stopsOf(c, st.stops);
    const find = (id: string) => st.stops.find((el) => el.dataset.anchor === id);
    let at = !st.following && st.anchor ? find(st.anchor.id) : undefined;
    if (!st.following && st.anchor && !at) {
      const next = refindRef.current?.(st.anchor.id);
      if (next) { st.anchor = { id: next, offset: st.anchor.offset }; at = find(next); }
    }
    const boxes = at ? [boxOf(at)] : [];
    const target = placement(st.following, st.anchor, boxes, s.clientHeight, s.scrollHeight);
    if (target === null || Math.abs(s.scrollTop - target) < 1) return;
    // The scroll event this causes reads back the same anchor, so no flag is needed.
    s.scrollTop = target;
  }, [scroller, content]);

  const read = useCallback(() => {
    const s = scroller.current;
    const c = content.current;
    if (!s || !c) return;
    const st = state.current;
    st.following = atBottom(s.scrollTop, s.clientHeight, s.scrollHeight);
    st.stops = stopsOf(c, st.stops);
    // Halving reads a few stops, however long the line.
    const stops = st.stops;
    st.anchor = capture({ length: stops.length, at: (i) => (stops[i] ? boxOf(stops[i]) : undefined) }, s.scrollTop);
    setFollowing(st.following);
    if (st.following) setUnseen(false);
  }, [scroller, content]);

  // Switching conversations: put the old position away, bring the new one back.
  useLayoutEffect(() => {
    const saved = remembered.get(rememberAs);
    const st = state.current;
    st.stops = [];
    st.anchor = saved?.anchor ?? null;
    st.following = saved?.following ?? true;
    st.tail = null;
    setUnseen(false);
    setFollowing(st.following);
    place();
    return () => {
      remembered.set(rememberAs, { anchor: st.anchor, following: st.following });
    };
  }, [rememberAs, place]);

  // Every new copy, page or token: restore first, then decide about "New messages".
  useLayoutEffect(() => {
    // The line changed: its stops are read afresh, so no replaced element is measured.
    state.current.stops = [];
    place();
    const st = state.current;
    if (!st.following && grewAtEnd(st.tail, tail)) setUnseen(true);
    st.tail = tail;
  }, [tail, version, place]);

  useEffect(() => {
    const s = scroller.current;
    const c = content.current;
    if (!s || !c) return;
    const onScroll = () => read();
    s.addEventListener("scroll", onScroll, { passive: true });
    // A resize rewraps every paragraph; put the same line back at the same height.
    const ro = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(() => place());
    // Border boxes: room made for the composer changes padding, not content.
    ro?.observe(s, { box: "border-box" });
    ro?.observe(c, { box: "border-box" });
    return () => {
      s.removeEventListener("scroll", onScroll);
      ro?.disconnect();
    };
  }, [scroller, content, read, place]);

  const jumpToEnd = useCallback(() => {
    const st = state.current;
    st.following = true;
    setFollowing(true);
    setUnseen(false);
    place();
  }, [place]);

  return { unseen, following, jumpToEnd };
}
