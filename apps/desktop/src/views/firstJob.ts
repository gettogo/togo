import { useRef } from "react";

/**
 * The job the window opens on when the reader has not chosen one: the first
 * candidate the copy names, kept from then on. A question closing there, or
 * another job starting to wait, never moves the reader to another job.
 */
export function useFirstJob(candidate: string | null): string | null {
  const pinned = useRef<string | null>(null);
  if (pinned.current === null && candidate !== null) pinned.current = candidate;
  return pinned.current;
}
