package engine

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/approval"
	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
	"github.com/gettogo/togo/helper/internal/inspection"
	"github.com/gettogo/togo/helper/internal/panelock"
)

// Every answer to a session goes out under the session's answer lock
// (panelock.AcquireAnswers), the same lock the approvals store takes for
// the Lock Screen and the Watch, and the workspace for its answers. Under
// it the request is checked once more: an answer this process already sent
// to the same question is not sent a second time while the agent has not
// yet recorded the first. A hook reply or a server call has no screen to
// look at, so without this two devices could both answer.
//
// That memory lasts only until the agent's record catches up. It ends
// when the record shows the question closed or gone, when the question is
// asked anew, when the chat starts over, the agent is restarted or exits,
// or its endpoint is replaced, and after answerMemory in any case.

// answerMemory is how long an answer sent from here keeps a second one
// back while the agent records nothing. It is hookHintAfter, the time
// version 1 already gives an agent's records to arrive before it says
// they are missing; after it a person may answer again.
var answerMemory = hookHintAfter

// sentAnswer is an answer this process sent to a question item.
type sentAnswer struct {
	print string
	at    time.Time
	era   answerEra
	// doubt is set for keys that may have gone out and were not seen
	// taken: it holds a second answer back until the question closes or
	// is asked anew, however long that takes. The approval store
	// also keeps a digest across helper restarts.
	doubt bool
}

// answerEra is what must stay the same for a sent answer to still stand
// for the question: the chat, the agent's run in its pane and endpoint.
type answerEra struct {
	conv       uint64
	relaunched time.Time
	exits      uint64
	endpoint   string
}

func (e *Engine) answerEra(s *sess) answerEra {
	e.eps.mu.Lock()
	ep := e.eps.byID[s.id]
	e.eps.mu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	return answerEra{conv: s.convGen, relaunched: s.relaunchedAt, exits: s.exits.Load(), endpoint: ep.generation}
}

type answeringKey struct{}

// insideAnswer reports that ctx is an answer's own call into Act, past the
// lock and the memory.
func insideAnswer(ctx context.Context) bool {
	v, _ := ctx.Value(answeringKey{}).(bool)
	return v
}

// answerLocked checks and keeps the memory of sent answers for every
// answer, whoever holds the session's answer lock: one the workspace
// already holds is not taken twice.
func (e *Engine) answerLocked(ctx context.Context, s *sess, req harness.ActionRequest) (harness.ActionResult, error) {
	ctx, release, err := panelock.AcquireAnswers(ctx, s.id)
	if err != nil {
		return harness.ActionResult{}, err
	}
	defer release()
	ctx = context.WithValue(ctx, answeringKey{}, true)
	// What Act refuses before anything else, it still refuses first.
	if _, ok := s.ad.Actions[req.Action]; !ok {
		return e.Act(ctx, req)
	}
	if _, err := checkArgs(req.Args); err != nil {
		return harness.ActionResult{}, err
	}
	// The record says it was answered: no call or reply goes, whichever
	// way the adapter answers. The hook and keys ways look again inside.
	// One read of the item decides: answered already, asked anew since the
	// answer was pinned, and what the answer goes to.
	era := e.answerEra(s)
	s.mu.Lock()
	it, found := e.log.Get(s.id, req.Target)
	it = harness.Clone(it)
	reused := s.asksSeen[req.Target].reused
	_, open := s.needs.open[req.Target]
	print := ""
	if found {
		print = s.answerPrintLocked(it)
	}
	s.mu.Unlock()
	// A phone may still have a question from before the helper restarted.
	// OpenCode 2 routes by the native ids in the target, so only a request
	// the session itself still reports can choose a reply path.
	if s.openCode2() && (!found || it.Question == nil || !open && len(it.Question.Answered) == 0) {
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The question changed", Reason: harness.ReasonChanged}, nil
	}
	if found && it.Question != nil && len(it.Question.Answered) == 0 {
		key := questionIdentity(it)
		if e.questionInDoubt(s.id, key) {
			return harness.ActionResult{Result: harness.ResultFailed, Reason: harness.ReasonDoubt,
				Message: "An earlier answer may have reached this question. Check the terminal"}, nil
		}
		ctx = approval.ForQuestion(ctx, key, func() bool {
			if e.answerEra(s) != era {
				return false
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			current, ok := e.log.Get(s.id, req.Target)
			return ok && !s.answering[req.Target] && current.Question != nil &&
				len(current.Question.Answered) == 0 && s.answerPrintLocked(current) == print
		})
	}
	if found && it.Question != nil {
		asks := asksOf(it)
		ctx = approval.WithStillOpen(ctx, func() bool {
			if e.answerEra(s) != era {
				return false
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			now, ok := e.log.Get(s.id, req.Target)
			return ok && !s.answering[req.Target] && now.Question != nil && len(now.Question.Answered) == 0 && asksOf(now) == asks
		})
	}
	if e.answeredHereAs(s, req.Target, print) || found && it.Question != nil && len(it.Question.Answered) > 0 {
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The question was already answered",
			Reason: harness.ReasonAnswered}, nil
	}
	if pin := pinnedTo(ctx); pin != "" && pin != print || pin == "" && reused {
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The question changed", Reason: harness.ReasonChanged}, nil
	}
	if !found || it.Question == nil {
		// What it asks is not known here, so nobody was shown it. The hook
		// and keys ways refuse it inside; a call would go out.
		return harness.ActionResult{Result: harness.ResultFailed, Message: "The question is no longer open", Reason: harness.ReasonClosed}, nil
	}
	if q := it.Question; q.Answerable != nil && !*q.Answerable {
		return harness.ActionResult{Result: harness.ResultFallback, Message: "Answer this question in the terminal"}, nil
	}
	if !mayAnswer(it.Question, sentAnswers(req.Args["answers"])) {
		return harness.ActionResult{Result: harness.ResultFailed, Message: inspection.NotWhole}, nil
	}
	if it.Question.Occurrence != "" {
		// The runner can see the next request before the mapper does.
		ctx = rpc.WithRequestOccurrence(ctx, it.Question.Occurrence)
	}
	// What the answer goes to is taken before it goes: a question asked
	// anew, or another endpoint, while the call is under way is not the
	// one it answered.
	s.mu.Lock()
	if s.answering == nil {
		s.answering = map[string]bool{}
	}
	s.answering[req.Target] = false
	s.mu.Unlock()
	phone := s.phoneBegins(req.Target, sentAnswers(req.Args["answers"]))
	res, err := e.Act(ctx, req)
	s.phoneReturned(req.Target, phone, res, err)
	s.mu.Lock()
	closed := s.answering[req.Target]
	delete(s.answering, req.Target)
	s.mu.Unlock()
	doubt := err == nil && res.Reason == harness.ReasonDoubt
	if err != nil || (res.Result != harness.ResultApplied && !doubt) || closed || print == "" ||
		e.answerEra(s) != era || e.questionPrint(s, req.Target) != print {
		return res, err
	}
	s.mu.Lock()
	if s.answered == nil {
		s.answered = map[string]sentAnswer{}
	}
	s.answered[req.Target] = sentAnswer{print: print, at: e.cfg.Now(), era: era, doubt: doubt}
	s.mu.Unlock()
	return res, err
}

// answeredHere reports whether an answer from this process still stands
// for the question target as it is now, and forgets one that no longer
// does.
func (e *Engine) answeredHere(s *sess, target string) bool {
	return e.answeredHereAs(s, target, e.questionPrint(s, target))
}

// answeredHereAs is answeredHere for the question as print, read once by
// the caller.
func (e *Engine) answeredHereAs(s *sess, target, print string) bool {
	era := e.answerEra(s)
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.answered[target]
	if !ok {
		return false
	}
	if print == "" || a.print != print || a.era != era || !a.doubt && e.cfg.Now().Sub(a.at) >= answerMemory {
		delete(s.answered, target)
		return false
	}
	return true
}

// answeredSeenLocked forgets the answer sent to an item the record shows
// closed, or no longer a question, and notes it for an answer under way.
// Called for every item published.
func (s *sess) answeredSeenLocked(it harness.Item) {
	if it.Question != nil && len(it.Question.Answered) == 0 {
		return
	}
	delete(s.answered, it.ID)
	if _, ok := s.answering[it.ID]; ok {
		// Closed while an answer to it is under way: whatever is open
		// under the id afterwards was asked again.
		s.answering[it.ID] = true
	}
}

// A reply to OpenCode 2 can start before the phone copy opens. Pin the
// reservation from the start, so opening its own copy doesn't invalidate
// the HTTP check or forget an answer already sent. A screen or hook can
// take over with the same words, so keep every other RequestID in the pin.
// This process-local token never enters the durable question identity.
func (s *sess) answerPrintLocked(it harness.Item) string {
	if s.openCode2() && it.Question != nil {
		if o := s.needs.offers[it.ID]; o != nil && o.token != "" && o.linked == it.Question.RequestID {
			return "offer:" + o.token + "|" + asksOf(it)
		}
	}
	return printOf(it)
}

// printOf identifies an item already read: its kind, id and the
// time it was asked, and everything its question or approval holds, every
// field walked by reflection, so a field added later is in it by itself.
// The answered flag is left out on purpose: whether it was answered is
// looked at on its own, and an answer recorded must not make the same
// question another one.
func printOf(it harness.Item) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s|%s|%s|", it.Kind, it.ID, it.At.UTC().Format(time.RFC3339Nano))
	if q := it.Question; q != nil {
		c := *q
		c.Answered, c.Decided = nil, ""
		printValue(&b, reflect.ValueOf(c))
	} else {
		printValue(&b, reflect.ValueOf(it.Approval))
	}
	return b.String()
}

// asksOf is printOf apart from the request linked to the question, which
// can be opened for it, or found on screen, while its answer is typed.
func asksOf(it harness.Item) string {
	if it.Question != nil {
		q := *it.Question
		q.RequestID = ""
		it.Question = &q
	}
	return printOf(it)
}

// printValue writes v with every field, followed through pointers, slices
// and maps in a fixed order.
func printValue(b *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Invalid:
		b.WriteString("nil")
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		b.WriteString("&")
		printValue(b, v.Elem())
	case reflect.Struct:
		if t, ok := v.Interface().(time.Time); ok {
			b.WriteString(t.UTC().Format(time.RFC3339Nano))
			return
		}
		b.WriteString("{")
		for i := range v.NumField() {
			if !v.Type().Field(i).IsExported() {
				continue
			}
			fmt.Fprintf(b, "%s:", v.Type().Field(i).Name)
			printValue(b, v.Field(i))
			b.WriteString(";")
		}
		b.WriteString("}")
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			b.WriteString("nil")
			return
		}
		b.WriteString("[")
		for i := range v.Len() {
			printValue(b, v.Index(i))
			b.WriteString(",")
		}
		b.WriteString("]")
	case reflect.Map:
		if v.IsNil() {
			b.WriteString("nil")
			return
		}
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i]) < fmt.Sprint(keys[j]) })
		b.WriteString("map[")
		for _, k := range keys {
			fmt.Fprintf(b, "%q:", fmt.Sprint(k))
			printValue(b, v.MapIndex(k))
			b.WriteString(",")
		}
		b.WriteString("]")
	case reflect.String:
		fmt.Fprintf(b, "%q", v.String())
	default:
		fmt.Fprint(b, v.Interface())
	}
}

// questionPrint identifies what the item target asks now, apart from
// whether it was answered; "" when there is no such item. When it was
// asked is part of it: an agent asking the same again under the same id
// asks anew.
func (e *Engine) questionPrint(s *sess, target string) string {
	s.mu.Lock()
	it, ok := e.log.Get(s.id, target)
	defer s.mu.Unlock()
	if !ok {
		return ""
	}
	return s.answerPrintLocked(it)
}
