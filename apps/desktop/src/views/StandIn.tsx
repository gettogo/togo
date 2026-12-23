import { choiceWords } from "./words";
import { isRule, type Rule } from "./answerGuard";
import type { Question } from "./props";
import type { ShieldEntry, Via } from "./useAnswerShield";

// Stand-in answers for the sample build only: buttons that send nothing
// and only record what would have been pressed, so the guard can be tried
// and tested before this window answers anything. The page also keeps
// every refusal with its reason, and ?unguard=<rule> switches exactly one
// rule off to show that the rule's test then fails. ?approving=<choice>
// names the choice Return on the question's ground would press, which no
// record names yet. Nothing of this is in the app build.

export type GuardRecord = ShieldEntry | { readonly type: "answer"; readonly request: string; readonly choice: string; readonly via: Via; readonly at: number };

declare global {
  interface Window {
    __guardLog?: GuardRecord[];
  }
}

export interface StandIn {
  readonly off: ReadonlySet<Rule>;
  readonly approving: string | null;
  readonly report: (e: ShieldEntry) => void;
  readonly answer: (request: string, choice: string, via: Via) => void;
}

let made: StandIn | null = null;

export function standIn(): StandIn {
  if (made) return made;
  const params = new URLSearchParams(location.search);
  const unguard = params.get("unguard");
  const log = () => (window.__guardLog ??= []);
  made = {
    off: new Set<Rule>(unguard && isRule(unguard) ? [unguard] : []),
    approving: params.get("approving"),
    report: (e) => { log().push(e); },
    answer: (request, choice, via) => {
      log().push({ type: "answer", request, choice, via, at: performance.now() });
      // The sample can take the question away at once, before the browser's follow-up click.
      window.dispatchEvent(new CustomEvent("togo:stand-in", { detail: { request, choice } }));
    },
  };
  return made;
}

export function StandInChoices({ q, pick }: { q: Question; pick: readonly string[] }) {
  const choices = q.choices.filter((c) => pick.includes(c.id));
  if (q.state !== "open" || choices.length === 0) return null;
  return (
    <div className="keys" data-stand-in="">
      {choices.map((c) => (
        // No transform on press: the guard would read a pressed button as one that moves.
        <button key={c.id} type="button" tabIndex={0} className="btn" style={{ transform: "none" }} data-choice={c.id}>{choiceWords(c)}</button>
      ))}
    </div>
  );
}
