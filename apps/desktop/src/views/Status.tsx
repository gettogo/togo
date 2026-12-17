import type { Machine } from "./props";
import { clock } from "./words";

// The connection, said in words in a quiet row under the sheet's head.
// Nothing here offers to fix it: the window only reads, so it explains
// what the reader sees.

export function Banner({ machine }: { machine: Machine }) {
  if (machine.helperChange) {
    const { knownHostId, newHostId } = machine.helperChange;
    return (
      <div className="banner" role="status">
        <b>A different helper answered on {machine.name}.</b>
        <span>
          Showing the copy from the helper you know, as it was{machine.verifiedAt ? ` at ${clock(machine.verifiedAt)}` : ""}. Known{" "}
          <code>{knownHostId}</code>, new <code>{newHostId}</code>.
        </span>
      </div>
    );
  }
  switch (machine.phase) {
    case "offline":
      return (
        <div className="banner" role="status">
          <b>Offline.</b>
          <span>
            {machine.verifiedAt ? `This is how ${machine.name} looked at ${clock(machine.verifiedAt)}.` : `Nothing from ${machine.name} has been verified yet.`} Questions may have
            been answered since.
          </span>
        </div>
      );
    case "refreshing":
      return (
        <div className="banner" role="status">
          <span>Refreshing from {machine.name}. You can keep reading.</span>
        </div>
      );
    case "unsupported":
      return (
        <div className="banner" role="status">
          <b>The helper on {machine.name} cannot show jobs here yet.</b>
          <span>Update it with <code>togo update</code> in a terminal on that machine, then open this window again.</span>
        </div>
      );
    default:
      return null;
  }
}

/** The page before any job is open: connecting, empty or just waiting for a choice. */
export function Blank({ machine, jobs, waiting }: { machine: Machine; jobs: number; waiting: number }) {
  if (machine.phase === "connecting" && jobs === 0) {
    return (
      <div className="blank" aria-busy="true">
        <h2>Connecting to {machine.name}</h2>
        <p>Reading the jobs running there. This usually takes a moment.</p>
      </div>
    );
  }
  if (machine.phase === "unsupported" && jobs === 0) {
    return (
      <div className="blank">
        <h2>This helper is too old for the window</h2>
        <p>
          Run <code>togo update</code> on {machine.name}. Jobs show here once the helper can share them.
        </p>
      </div>
    );
  }
  if (jobs === 0) {
    return (
      <div className="blank">
        <h2>Nothing here yet</h2>
        <p>Start an agent inside tmux on {machine.name}, for example in a terminal there. Its job shows up here on its own.</p>
      </div>
    );
  }
  return (
    <div className="blank">
      <h2>{waiting > 0 ? (waiting === 1 ? "One job needs you" : `${waiting} jobs need you`) : "Nothing needs you"}</h2>
      <p>Choose a job in the list to read it. Arrow keys move through the list and Return opens a job.</p>
    </div>
  );
}
