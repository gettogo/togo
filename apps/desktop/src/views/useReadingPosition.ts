import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { atBottom, capture, grewAtEnd, placement, type Anchor, type Box, type Tail } from "./anchor";

// Where each conversation was being read, for as long as the window is open,
// so switching jobs or between Split and Focus comes back to the same line.
const remembered = new Map<string, { anchor: Anchor | null; following: boolean }>();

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

function measure(content: HTMLElement): Box[] {
  const out: Box[] = [];
  content.querySelectorAll<HTMLElement>("[data-anchor]").forEach((el) => {
    out.push({ id: el.dataset.anchor!, top: el.offsetTop, height: el.offsetHeight });
  });
  return out;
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
  const state = useRef({ anchor: null as Anchor | null, following: true, tail: null as Tail | null });
  const [unseen, setUnseen] = useState(false);
  const [following, setFollowing] = useState(true);

  const place = useCallback(() => {
    const s = scroller.current;
    const c = content.current;
    if (!s || !c) return;
    const st = state.current;
    const boxes = st.following ? [] : measure(c);
    if (!st.following && st.anchor && !boxes.some((b) => b.id === st.anchor!.id)) {
      const next = refindRef.current?.(st.anchor.id);
      if (next) st.anchor = { id: next, offset: st.anchor.offset };
    }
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
    st.anchor = capture(measure(c), s.scrollTop);
    setFollowing(st.following);
    if (st.following) setUnseen(false);
  }, [scroller, content]);

  // Switching conversations: put the old position away, bring the new one back.
  useLayoutEffect(() => {
    const saved = remembered.get(rememberAs);
    const st = state.current;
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
    // Border boxes: room made for the dock changes padding, not content.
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
