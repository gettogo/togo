package watch

import (
	"context"
	"crypto/sha256"
	"strings"
	"time"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// How output becomes "working".
//
// Output alone is a poor sign of work: an agent paints a banner when it
// starts, repaints its whole screen when a client attaches or resizes the
// window, and redraws its status line while it waits at the input box.
// So:
//   - output in the redrawGrace after the pane's size or client count
//     changed is ignored outright, for status and the activity bars alike;
//   - an agent that draws a working indicator (detect.KnowsBusy) is
//     working only while the screen shows it, and its turn is over once
//     the indicator is gone, even if redraws continue;
//   - any other program is working only after startupGrace has passed
//     since the tap attached and output has run for sustainedOutput;
//   - for a program without an indicator, output soon after a client sent
//     input is the program echoing what the user types (the input box, a
//     shell's command line), not work, until the session is working;
//   - for a coding agent without an indicator, output that leaves the
//     screen's text as it was is no output at all: Vibe draws its own
//     blinking cursor at the idle input box, so its pane never falls
//     silent.
const (
	redrawGrace     = 2 * time.Second
	startupGrace    = 5 * time.Second
	sustainedOutput = 2 * time.Second
	// burstGap is the longest pause inside one run of output. The tap
	// reports output at most once a second.
	burstGap = 2500 * time.Millisecond
	// busyCheckEvery spaces the screen reads that look for the working
	// indicator while a session works; busyMissesToSettle reads in a row
	// without it end the turn.
	busyCheckEvery     = 2 * time.Second
	busyMissesToSettle = 2
	// maxVouched bounds how long a harness feed's "the turn still runs"
	// keeps a silent pane working. A feed can be wrong for good (OpenCode's
	// stream dropped as the turn ended, an omp or Pi session file that
	// never records the end of a turn that failed on screen), and a done
	// that never comes is the worst miss; after this the pane decides.
	maxVouched = 3 * time.Minute
	// maxAgentsVouched bounds how long agents the turn started (subagents
	// still running after the main turn ended) keep a silent pane working.
	// Longer than maxVouched, because a batch of agents runs for many
	// minutes while the main agent sits at its prompt; still bounded,
	// because a row can stay "running" for good (an agent file that stops
	// without a last record).
	maxAgentsVouched = 30 * time.Minute
	// typingWindow is how long after a client's last input the output is
	// taken for its echo. The tap reports output at most once a second and
	// tmux stamps input to the second, so one second would miss the echo of
	// the last key; it stays below sustainedOutput plus turnSettle so a turn
	// started with Enter is read as work within a few seconds.
	typingWindow = 2 * time.Second
	// textIdlePoll spaces the screen reads of an agent whose output left
	// its text unchanged last time (a blinking cursor at an idle prompt).
	textIdlePoll = 8 * time.Second
)

func (w *Watcher) output(ctx context.Context, id string, e *entry) {
	if w.Ended(id) {
		return
	}
	now := w.now()
	if w.selfRedraw(ctx, id, e, now) {
		if e.prompt == "" {
			// A dialog the old size cut off (Copilot's folder trust
			// question in a short pane) can be whole after the resize:
			// read the screen once the redraw is drawn, without counting
			// the redraw as work.
			e.promptCheck = true
		}
		return
	}
	if e.prompt == "" && !e.working && w.typing(ctx, id, e, now) {
		return
	}
	if e.prompt == "" && w.textUnchanged(ctx, id, e) {
		return
	}
	if w.cfg.Activity != nil {
		w.cfg.Activity.RecordOutput(id)
	}
	if e.prompt != "" {
		p, ok, err := w.inspect(ctx, id)
		if err != nil {
			e.lastOutput, e.awaitingIdle = now, true
			return
		}
		if ok && p.Fingerprint == e.prompt {
			if w.askedAgain(id, e, p) {
				w.promptSeen(ctx, id, e, p)
			}
			return
		}
		w.clearPrompt(ctx, id, e)
		if !detect.KnowsBusy(e.agent) && w.statusIs(id, statusWorking) {
			// The turn the prompt paused goes on: its output is work at
			// once, so the silence after it settles the session. Cline
			// finishes within a second of an approval, a burst too short
			// to count as work, and nothing else would end the "working"
			// it showed before the prompt.
			e.working = true
		}
	}
	if detect.KnowsBusy(e.agent) {
		w.agentOutput(ctx, id, e, now)
		return
	}
	w.plainOutput(id, e, now)
}

// typing reports whether output at now is the echo of keys a client just
// sent: a program that draws no working indicator shows what the user types
// in its input box or on its command line, and that is output, not work.
// Only a session not yet working is asked: once the program works, its
// output counts whatever the user types over it. A failed read counts as
// no typing, which is how output was read before.
func (w *Watcher) typing(ctx context.Context, id string, e *entry, now time.Time) bool {
	if w.clientInput == nil || detect.KnowsBusy(e.agent) {
		return false
	}
	at, ok, err := w.clientInput(ctx, id)
	if err != nil || !ok {
		return false
	}
	return now.Sub(at) <= typingWindow
}

// selfRedraw reports whether output at now falls in the redraw window
// after the pane's size or attached clients changed. The first geometry
// seen only sets the baseline.
func (w *Watcher) selfRedraw(ctx context.Context, id string, e *entry, now time.Time) bool {
	if w.geometry != nil {
		if g, err := w.geometry(ctx, id); err == nil && g != e.geom {
			if e.geom != "" {
				e.quietUntil = now.Add(redrawGrace)
			}
			e.geom = g
		}
	}
	return now.Before(e.quietUntil)
}

// settle runs after silence: a prompt on screen is reported, otherwise the
// session is idle and its owner is told it is done, unless the agent's
// feed says its turn, or an agent the turn started, still runs.
func (w *Watcher) settle(ctx context.Context, id string, e *entry) {
	e.working, e.promptCheck, e.busyMisses = false, false, 0
	p, ok, err := w.inspect(ctx, id)
	switch {
	case err != nil && e.prompt != "":
		// The prompt may still be up; look again on the next tick.
		e.awaitingIdle = true
	case err != nil:
		w.setStatus(id, statusIdle)
	case ok:
		w.promptSeen(ctx, id, e, p)
	case w.waitsOnUser(id):
		// A question or approval waits (one the screen does not show, or
		// one answered through the agent's API): no idle, no done, and
		// no limit; the silence is looked at again after an idle window.
		now := w.now()
		e.awaitingIdle, e.lastOutput, e.busyHold = true, now, now.Add(w.idleWindow())
	case w.vouched(id, e):
		// The agent's own feed says its turn goes on (a model thinking
		// without streaming): the session stays working and the silence
		// is looked at again after another full idle window, the screen
		// included, not after the next two indicator reads.
		w.clearPrompt(ctx, id, e)
		now := w.now()
		e.working, e.awaitingIdle, e.lastOutput = true, true, now
		e.busyHold = now.Add(w.idleWindow())
	default:
		e.vouchedSince = time.Time{}
		w.clearPrompt(ctx, id, e)
		w.setStatus(id, statusIdle)
		w.notify(id, wire.LevelDone, w.sessionName(ctx, id), "")
	}
}

// vouched reports whether the feed's word keeps a silent session working:
// it says the turn runs, or that agents the turn started still do, and has
// not said so alone for too long (maxVouched for the turn, maxAgentsVouched
// for its agents) since the pane last showed the agent busy.
func (w *Watcher) vouched(id string, e *entry) bool {
	limit := maxVouched
	switch {
	case w.feedWorking(id):
	case w.agentsWorking(id):
		limit = maxAgentsVouched
	default:
		e.vouchedSince = time.Time{}
		return false
	}
	now := w.now()
	if e.vouchedSince.IsZero() {
		e.vouchedSince = now
	}
	return now.Sub(e.vouchedSince) < limit
}

// agentOutput handles output from an agent with a working indicator: it
// marks the session working only when the indicator is on screen.
func (w *Watcher) agentOutput(ctx context.Context, id string, e *entry, now time.Time) {
	e.lastOutput = now
	if e.working {
		e.awaitingIdle = true
		return
	}
	e.lastBusyCheck = now
	if !w.busy(ctx, id, e) {
		e.promptCheck = true
		return
	}
	e.busyMisses, e.vouchedSince = 0, time.Time{}
	if e.outputSeen(now) {
		w.setStatus(id, statusWorking)
	}
}

// plainOutput handles output from a program without a known indicator.
func (w *Watcher) plainOutput(id string, e *entry, now time.Time) {
	e.vouchedSince = time.Time{} // the pane shows work again
	if e.burstStart.IsZero() || now.Sub(e.lastOutput) > burstGap {
		e.burstStart = now
	}
	e.lastOutput = now
	if e.working {
		e.awaitingIdle = true
		return
	}
	starting := !e.attachedAt.IsZero() && now.Sub(e.attachedAt) < startupGrace
	if starting || now.Sub(e.burstStart) < sustainedOutput {
		e.promptCheck = true
		return
	}
	if e.outputSeen(now) {
		w.setStatus(id, statusWorking)
	}
}

// turnOver reports whether a working agent with an indicator has stopped
// showing it on busyMissesToSettle reads in a row, so its turn ended even
// though redraws keep the pane from falling silent.
func (w *Watcher) turnOver(ctx context.Context, id string, e *entry, now time.Time) bool {
	if !e.working || !detect.KnowsBusy(e.agent) || now.Sub(e.lastBusyCheck) < busyCheckEvery || now.Before(e.busyHold) {
		return false
	}
	e.lastBusyCheck = now
	if w.busy(ctx, id, e) {
		e.busyMisses, e.vouchedSince = 0, time.Time{}
		return false
	}
	e.busyMisses++
	return e.busyMisses >= busyMissesToSettle
}

// busy reads the screen for the agent's working indicator. A failed read
// counts as busy, so a tmux hiccup never ends a turn.
func (w *Watcher) busy(ctx context.Context, id string, e *entry) bool {
	screen, err := w.capture(ctx, id)
	if err != nil {
		return e.working
	}
	return detect.Busy(e.agent, screen)
}

// StatusReader reads back the status a StatusSink holds. A sink that
// implements it lets the watcher correct a stale "working".
type StatusReader interface {
	Status(id string) string
}

// checkPrompt looks for a prompt once output that did not mark the session
// working fell silent; without one it checks the status is not stale.
func (w *Watcher) checkPrompt(ctx context.Context, id string, e *entry) {
	p, ok, err := w.inspect(ctx, id)
	switch {
	case err != nil:
	case ok:
		w.promptSeen(ctx, id, e, p)
	default:
		w.staleWorking(ctx, id, e)
	}
}

// staleWorking ends a "working" status that the screen no longer bears
// out: an agent with a working indicator shows neither it nor a prompt.
// It happens when a turn is interrupted at a permission prompt: the
// prompt already settled the session without changing its status, the
// hooks that set "working" send no Stop after an interrupt, and the
// output the interrupt draws is no work. An interrupt is no finished
// turn, so no done notification goes out.
func (w *Watcher) staleWorking(ctx context.Context, id string, e *entry) {
	if !w.statusIs(id, statusWorking) || !detect.KnowsBusy(e.agent) || w.busy(ctx, id, e) {
		return
	}
	w.setStatus(id, statusIdle)
}

// statusIs reports whether the status sink reads back status for id; a
// sink that cannot read back says no.
func (w *Watcher) statusIs(id, status string) bool {
	r, ok := w.cfg.Status.(StatusReader)
	return ok && r.Status(id) == status
}

// textUnchanged reports whether output from a coding agent without a
// working indicator left the screen's text as it last was: a cursor it
// draws itself blinking (Vibe), not work. The screen is read at most every
// promptPoll, and every textIdlePoll once it was found unchanged; output in
// between gets the last read's verdict. Plain shells, custom commands and
// agents with an indicator are not read here, and a failed read counts as
// a change.
func (w *Watcher) textUnchanged(ctx context.Context, id string, e *entry) bool {
	if !codingAgent(e.agent) || detect.KnowsBusy(e.agent) {
		return false
	}
	every := promptPoll
	if e.textSame {
		every = textIdlePoll
	}
	if !e.textAt.IsZero() && w.now().Sub(e.textAt) < every {
		return e.textSame
	}
	_, err := w.readText(ctx, id, e)
	return err == nil && e.textSame
}

// readText captures the screen and notes whether its text changed since
// the last read.
func (w *Watcher) readText(ctx context.Context, id string, e *entry) (string, error) {
	e.textAt = w.now()
	screen, err := w.capture(ctx, id)
	if err != nil {
		e.textSame = false
		return "", err
	}
	sum := screenSum(e.agent, screen)
	e.textSame = e.textSum == sum
	e.textSum = sum
	return screen, nil
}

// inspectText is inspect for a coding agent's redraw poll: the read also
// serves textUnchanged, so the two do not both read the screen.
func (w *Watcher) inspectText(ctx context.Context, id string, e *entry) (detect.Prompt, bool, error) {
	if detect.KnowsBusy(e.agent) {
		return w.inspect(ctx, id)
	}
	screen, err := w.readText(ctx, id, e)
	if err != nil {
		return detect.Prompt{}, false, err
	}
	p, ok := detect.Detect(screen)
	return p, ok, nil
}

// decor is the animation an agent draws at the start of its lines while it
// waits: Amp's welcome screen spins an orb of dots beside "Welcome to Amp".
var decor = map[string]string{"amp": " •●·.:"}

// screenSum is the screen's text for telling work from animation: without
// the run of decor characters that starts each line, for an agent that
// draws one.
func screenSum(agent, screen string) [sha256.Size]byte {
	cut := decor[agent]
	if cut == "" {
		return sha256.Sum256([]byte(screen))
	}
	lines := strings.Split(screen, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimLeft(l, cut)
	}
	return sha256.Sum256([]byte(strings.Join(lines, "\n")))
}
