import type { NeedPatch, PatchKey, PatchOf } from "./views/Work";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useSnapshot } from "./data/react";
import { answerable, anchorFor, changeFor, draft as draftOf, jobs, line as lineOf, question, redirect } from "./data/select";
import type { Store } from "./data/store";
import { formsOf, recordedAnswers, toDraft, toGroups, toHead, toItems, toMachine, toQuestion, toRun } from "./views/adapt";
import type { Layout, Question } from "./views/props";
import { useFirstJob, useScope } from "./views/firstJob";
import { ReplyMemory } from "./views/ReplyMemory";
import { Window, type OpenConversation } from "./views/Window";

// Read when the window mounts, so the preview can name a job to open first.
const params = () => new URLSearchParams(location.search);

// Another host or epoch starts the window afresh: its first job, its
// announcements and its reading positions. A reconnect keeps them.
export function App({ store }: { store: Store }) {
  const s = useSnapshot(store);
  const scope = useScope(s.hostId, s.epoch);
  return <Scoped key={scope} store={store} scope={scope} />;
}

function Scoped({ store, scope }: { store: Store; scope: string }) {
  const s = useSnapshot(store);
  const projects = useMemo(() => jobs(s), [s]);
  const all = projects.flatMap((p) => p.jobs);
  const [picked, setPicked] = useState<string | null>(() => params().get("open"));
  // Start on the first job that needs a person, once the copy names one, and stay there.
  // A copy still being read may not hold the first job yet.
  const first = useFirstJob(s.sync === "starting" ? null : all.find((j) => j.needsYou)?.conversation.id ?? all[0]?.conversation.id ?? null);
  const openId = picked ? redirect(s, picked) : first ? redirect(s, first) : null;

  const machine = toMachine(s, "This machine");
  let unreadable = 0;
  for (const r of s.rows.values()) if (r.kind === "unreadable") unreadable++;
  const groups = useMemo(() => toGroups(projects, unreadable), [projects, unreadable]);

  const job = all.find((j) => j.conversation.id === openId) ?? null;
  const line = useMemo(() => (openId ? lineOf(s, openId) : null), [s, openId]);
  const conversation = useMemo<OpenConversation | null>(() => {
    const head = line ? toHead(line) : null;
    if (!line || !head || !job) return null;
    const items = toItems(line.entries, line.conversation?.agent ?? "");
    const questions = new Map<string, Question>();
    const forms = formsOf(line.entries);
    const answers = recordedAnswers(line.entries);
    const ids = new Set(job.requests.map((r) => r.id));
    for (const it of items) if (it.kind === "question") ids.add(it.requestId);
    for (const id of ids) {
      const v = question(s, id);
      const form = v?.request.form ? undefined : forms.get(id);
      // Only a live request can offer a form. An older transcript is display-only.
      const can = form ? null : answerable(s, id);
      const given = s.answers.get(id);
      const recorded = answers.get(id);
      if (v) questions.set(id, {
        ...toQuestion(v, machine.name), agent: head.agent, agentId: job.conversation.agent, projectName: head.projectName, ...(form ? { form } : {}),
        ...(recorded ? { recorded } : {}),
        ...(can ? { answerable: can.choices } : {}),
        ...(given && given.rev === v.request.rev ? { given: { phase: given.phase, ...(given.reason ? { reason: given.reason } : {}) } } : {}),
      });
    }
    const run = job.activeRun ?? job.lastRun;
    return { head, items, questions, running: !!job.activeRun && !job.needsYou, lastRun: run ? toRun(run) : null };
  }, [s, line, job, machine.name]);

  // Every position seen, so a message that leaves the line can still be placed.
  const seen = useRef(new Map<string, string>());
  for (const e of line?.entries ?? []) if (e.kind === "message") seen.current.set(e.message.id, e.message.position);
  const refind = useCallback((id: string) => {
    const pos = seen.current.get(id);
    return line && pos ? anchorFor(line, id, pos) : null;
  }, [line]);

  // Bodies held by reference are read when their conversation is open.
  useEffect(() => {
    for (const e of line?.entries ?? []) if (e.kind === "message" && e.text?.state === "loading") store.loadBody(e.message.id);
  }, [line, store]);

  // A file's changed lines come from the change its run recorded under the
  // same path. They are read when a row shows them, never while drawing.
  const items = conversation?.items;
  const changeOf = useCallback((workId: string, path: string) => {
    const it = items?.find((x) => x.kind === "work" && x.work.id === workId);
    return openId && it?.kind === "work" && it.runId ? changeFor(s, openId, it.runId, path) : undefined;
  }, [s, items, openId]);
  const patchOf = useCallback<PatchOf>((workId, path) => {
    const c = changeOf(workId, path);
    if (!c) return undefined;
    const p = s.patches.get(c.id);
    if (!p || p.rev !== c.rev || p.state === "reading") return "reading";
    return p.state === "ready" ? p.file ?? undefined : undefined;
  }, [s, changeOf]);
  const patchKey = useCallback<PatchKey>((workId, path) => {
    const c = changeOf(workId, path);
    return c && `${c.id}\u0000${c.rev}`;
  }, [changeOf]);
  // Asking must not follow every new copy of the records, only a row that comes up.
  const latest = useRef(changeOf);
  latest.current = changeOf;
  const needPatch = useCallback<NeedPatch>((workId, path) => {
    const c = latest.current(workId, path);
    if (c) store.loadPatch(c.id);
  }, [store]);

  // The store saves each draft on its own clock, so switching jobs or
  // closing the window never drops typing.
  const view = openId ? draftOf(s, openId) : null;
  const d = view ? toDraft(view) : null;

  return (
    <ReplyMemory snapshot={s}>
      <Window
        scope={scope}
        stream={s.stream}
        groups={groups}
        machine={machine}
        openId={openId}
        conversation={conversation}
        draft={d?.draft ?? null}
        conflict={d?.conflict ?? null}
        onOpen={setPicked}
        onOlder={(id) => store.loadOlder(id)}
        onRetry={(id) => store.loadBody(id)}
        onDraft={(id, t) => store.editDraft(id, t)}
        // Keeping mine saves it over the other version; using theirs drops mine.
        onResolve={(id, k) => void (k === "mine" ? store.keepDraft(id) : store.discardDraft(id))}
        onShowSaved={(id) => store.showSavedDrafts(id)}
        onAnswer={(shown, choice) => void store.answer(shown, choice)}
        patchOf={patchOf}
        onNeedPatch={needPatch}
        patchKey={patchKey}
        refind={refind}
        initialLayout={(params().get("layout") as Layout | null) ?? "split"}
      />
    </ReplyMemory>
  );
}
