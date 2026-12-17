import { useEffect, useState, useSyncExternalStore } from "react";
import { samplePort } from "./data/sample";
import type { DraftView, Job } from "./data/view";
import { toDraft, toGroups, toHead, toItems, toMachine, toQuestion, toRun } from "./views/adapt";
import type { Layout, Question } from "./views/props";
import { StandIn } from "./views/standin";
import { Window, type OpenConversation } from "./views/Window";

// The browser preview runs on the sample port. A query string can hold the
// clock at a moment (?at=13000), skip the moving parts (?still), start in
// Focus (?layout=focus), open a job (?open=c06), show a second helper (?helper)
// or type into the open job's draft before the clock moves (?type=text).
const params = new URLSearchParams(location.search);

function useStore() {
  const [store] = useState(() => {
    const port = samplePort();
    const s = new StandIn(port);
    return { port, s, started: false };
  });
  useEffect(() => {
    // Development mode runs effects twice; the port is opened and stepped once.
    if (!store.started) store.started = true;
    else return params.has("still") ? undefined : store.port.autoplay(100);
    void store.s.start().then(() => {
      const typed = params.get("type");
      const open = params.get("open");
      if (typed && open) store.s.edit(open, typed);
      const at = Number(params.get("at") ?? 0);
      if (at) store.port.step(at);
      if (params.has("helper")) store.port.helperChange();
    });
    return params.has("still") ? undefined : store.port.autoplay(100);
  }, [store]);
  useSyncExternalStore(store.s.subscribe, store.s.getVersion);
  return store.s;
}

export function App() {
  const s = useStore();
  const projects = s.projects();
  const [openId, setOpenId] = useState<string | null>(params.get("open"));
  const jobs = projects.flatMap((p) => p.jobs);
  // Open the first job that needs a person, once, so the window starts on the question.
  const first = jobs.find((j) => j.needsYou)?.conversation.id ?? null;
  useEffect(() => {
    if (openId === null && first) setOpenId(first);
  }, [first, openId]);

  const machine = toMachine({ connection: s.connection, helperChange: s.helperChange, sync: s.connection ? "live" : "starting" }, "Sample machine");
  const groups = toGroups(projects, s.unreadable());

  const job: Job | null = jobs.find((j) => j.conversation.id === openId) ?? null;
  const line = openId ? s.line(openId) : null;
  const head = line ? toHead(line) : null;
  const conversation: OpenConversation | null = (() => {
    if (!line || !head || !job) return null;
    const items = toItems(line.entries, line.conversation?.agent ?? "");
    const questions = new Map<string, Question>();
    const ids = new Set<string>(job.requests.map((r) => r.id));
    for (const it of items) if (it.kind === "question") ids.add(it.requestId);
    for (const id of ids) {
      const v = s.question(id);
      if (v) questions.set(id, { ...toQuestion(v, machine.name), agent: head.agent, projectName: head.projectName });
    }
    // A question the line has not reached yet still gets its own stop at the end.
    for (const id of ids) if (!items.some((i) => i.kind === "question" && i.requestId === id)) items.push({ kind: "question", id: `q-${id}`, rev: "", requestId: id });
    return { head, items, questions, running: !!job.activeRun && !job.needsYou, lastRun: job.activeRun ? toRun(job.activeRun) : job.lastRun ? toRun(job.lastRun) : null };
  })();

  const d = openId ? s.drafts.get(openId) : undefined;
  const view: DraftView | null = openId
    ? { conversationId: openId, text: d?.unsaved ?? d?.saved?.text ?? "", saved: d?.saved ?? null, dirty: d?.unsaved != null, saving: d?.saving ?? false, conflict: d?.conflict ?? null, error: d?.error ?? null }
    : null;
  const draft = view ? toDraft(view) : null;

  return (
    <Window
      groups={groups}
      machine={machine}
      openId={openId}
      conversation={conversation}
      draft={draft?.draft ?? null}
      conflict={draft?.conflict ?? null}
      onOpen={setOpenId}
      onOlder={(id) => void s.loadOlder(id)}
      onDraft={(id, t) => s.edit(id, t)}
      onResolve={(id, k) => s.resolve(id, k)}
      initialLayout={(params.get("layout") as Layout | null) ?? "split"}
    />
  );
}
