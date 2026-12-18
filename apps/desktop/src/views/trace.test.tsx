// @vitest-environment jsdom
import { cleanup, fireEvent, render } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { useFileTrace } from "./trace";
import * as motion from "./motion";
import { WorkPane } from "./Work";
import type { Work } from "./props";

afterEach(cleanup);

function Pair({ page = "changes", folded = false }) {
  const body = useRef<HTMLDivElement>(null);
  useFileTrace(body, "chat", page);
  return (
    <div ref={body}>
      <div className="line">
        <div data-works="read edit">
          <button className="step-h" aria-expanded={!folded}>Group</button>
          {!folded && <button data-step="edit">Write</button>}
        </div>
      </div>
      <button data-file-step="read">same.ts</button>
      <button data-file-step="edit">same.ts</button>
    </div>
  );
}

it("traces the step, even when two operations used the same file", () => {
  const view = render(<Pair />);
  const [read, edit] = view.getAllByText("same.ts");
  fireEvent.focusIn(view.getByText("Write"));
  expect(read!.hasAttribute("data-linked")).toBe(false);
  expect(edit!.hasAttribute("data-linked")).toBe(true);
  view.rerender(<Pair page="read" />);
  expect(edit!.hasAttribute("data-linked")).toBe(false);
});

it("points back to the closed group only while the file is under the pointer", () => {
  const view = render(<Pair folded />);
  const group = view.getByText("Group");
  fireEvent.pointerOver(view.getAllByText("same.ts")[1]!);
  expect(group.hasAttribute("data-linked")).toBe(true);
  fireEvent.pointerOver(group);
  expect(group.hasAttribute("data-linked")).toBe(false);
});

it("turns the strip for a choice, never from another job's changes page", () => {
  const picture = vi.spyOn(motion, "picture");
  const pane = (job: string, page: string, picked: boolean) => {
    const work: Work = {
      id: job, title: "Edit", category: "edit", state: "ok", input: null, inputKind: null,
      output: null, exitCode: null, startedAt: "", endedAt: null, files: [{ path: "file", add: 1, del: 0 }],
    };
    return <WorkPane job={job} picked={picked} page={page} now={0}
      pages={[{ kind: "work", work }, { kind: "changes", works: [work] }]}
      onFile={() => {}} onPage={() => {}} plate={null} plateRef={{ current: null }} plateKey="" />;
  };
  try {
    const view = render(pane("one", "changes", false));
    view.rerender(pane("two", "two", true));
    expect(picture).not.toHaveBeenCalled();
    view.rerender(pane("two", "changes", true));
    expect(picture.mock.calls.some(([el]) => el?.classList.contains("work-body"))).toBe(true);
  } finally {
    picture.mockRestore();
  }
});
