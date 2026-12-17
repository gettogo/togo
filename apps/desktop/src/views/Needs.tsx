import type { ReactNode } from "react";

// "Needs you" has one look, set here and in the --need properties and the
// .hl and .ring rules in tokens.css. Change it there, not at each use.

/** Text marked as needing the reader, or plain text when it does not. */
export function NeedsMark({ on, children }: { on: boolean; children: ReactNode }) {
  return on ? <mark className="hl">{children}</mark> : <>{children}</>;
}

/** The shape half of "needs you"; always shown beside words that say it. */
export function NeedsRing() {
  return <i className="ring" aria-hidden="true" />;
}
