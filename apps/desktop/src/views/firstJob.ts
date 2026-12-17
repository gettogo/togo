import { useRef } from "react";

/**
 * The host and epoch the window shows, as one key. A reconnect to the same
 * ones keeps it; while a new copy is still unnamed the last key stands.
 */
export function useScope(hostId: string | null, epoch: string | null): string {
  const last = useRef("");
  if (hostId !== null && epoch !== null) last.current = `${hostId}\u0000${epoch}`;
  return last.current;
}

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
