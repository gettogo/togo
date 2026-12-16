package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/session"
	"github.com/gettogo/togo/helper/internal/wire"
)

// sess is one served session.
type sess struct {
	e    *Engine
	id   string
	info session.Session
	ad   *adapter

	ctx    context.Context
	cancel context.CancelFunc
	ready  chan struct{}
	once   sync.Once

	mu sync.Mutex
	// restoring suppresses intermediate history notifications under mu.
	restoring bool
	// restoreMark shares a lazy pane reading across one history snapshot.
	restoreMark func() (harness.Anchor, bool)
	// fromAgent is set while the items being published are the mappers'
	// reading of the agent's own records (observe.go).
	fromAgent bool
	// fromApprovals is set while the approval store's items are published,
	// fromNotice while the dialog guard's note is.
	fromApprovals, fromNotice bool
	initialReplay             *initialReplay
	// conv is the conversation the chat shows, as the mappers named it,
	// and convGen counts the times the chat started over for another one
	// (see conversation.go).
	conv    string
	convGen uint64
	// moves is the last harness.StateMoves the mappers reported.
	moves string
	// catalogPending: the harness's own command list is still being read;
	// the last command completion said so.
	catalogPending bool
	// hydrated is the conversation whose earlier messages were asked for,
	// and held are a feed's live records kept back while they load (see
	// history.go).
	hydrated string
	held     *heldRecords
	histGate historyGate // a read waiting for its stream (history_stream.go)
	// resume is the conversation the session showed before the helper
	// (or the agent's endpoint) restarted, kept while the chat does not
	// yet know its own: a read of its past that failed is tried again on
	// the feed's next record (history.go). Cleared once a mapper names the
	// conversation, when the chat starts over, and when a read succeeds.
	resume string
	// histFailed and histFails count the outright failures of reading one
	// conversation's past; histNoticed is the conversation whose chat was
	// told its earlier messages are not shown.
	histFailed  string
	histFails   int
	histNoticed string
	// histPartial is the conversation whose past was read only in part.
	histPartial string
	// starting serialises starting the harness's session for a setting
	// picked before the first prompt (startSession).
	starting   sync.Mutex
	env        harness.Env
	version    string
	planWarned bool // the unrecognised-todo-format line was logged
	gateOK     bool
	gateWhy    string
	// untested: the harness is newer than the adapter was checked against.
	// formatWatch: its session records are checked for a format the
	// adapter does not read (format.go). Both are set once, at the start.
	untested    bool
	formatWatch bool
	// formatRefused: a record named a newer format after the start. The
	// session has no summary from then on, as one refused at its start.
	formatRefused bool
	degraded      map[string]bool
	mappers       map[string]harness.Mapper // by mapper name, shared by feeds
	feeds         map[string]*feedRun
	last          map[string]json.RawMessage // latest record per feed
	anchors       map[string]*harness.Anchor
	mission       *missionState
	subs          map[harness.Subscriber]*subQueue
	queue         []queued
	// A queue carried across a restart waits for the new mapper to
	// confirm the original conversation before it can type.
	queueConv string
	sent      map[string]bool // queued prompts already typed, by item id
	phone     []phoneText
	// phoneAlias maps the agent's id of a prompt to the phone item that
	// took its place, so the record seen again stays that item. Cleared
	// when the chat starts over.
	phoneAlias map[string]string
	working    bool
	// stoppedAt is when a stop last ended the turn (see stopHold).
	stoppedAt time.Time
	// agentAt is when an agent the session's agent started last did
	// something live; agentsStale notes that rows without it were logged.
	agentAt     time.Time
	agentsStale bool
	// feedWorking is what the mappers last said about the turn, and
	// feedEndedAt when they last said it ended (see feedTrust).
	feedWorking bool
	feedEndedAt time.Time
	// awaitReply is set when a prompt from the phone was typed and
	// nothing the agent said has arrived since (see replyMissingLocked).
	awaitReply bool
	// awaitText is the prompt awaitReply waits on, never read as its error.
	awaitText string
	// turnEnds counts the turn ends seen; awaitEnds is how many there were
	// when the awaited prompt was about to be sent. A turn end judges only a
	// prompt sent before it (see afterTurnLocked).
	turnEnds  uint64
	awaitEnds uint64
	// exitNoticed is set once the chat was told the agent exited, until
	// it runs again.
	exitNoticed bool
	// paneGone is set while the hub says the agent exited, so its next run
	// (in a respawned pane) is noticed once (see paneMoved).
	paneGone atomic.Bool
	// pane is the session's pane as last read after the agent may have
	// restarted in it (pane_moved.go); nil until then. Guarded by mu.
	pane map[string]string
	// relaunching is set while an action restarts the agent in its pane.
	relaunching atomic.Bool
	// EndpointArgs prepares the replacement before the pane is respawned.
	restartPending atomic.Bool
	draining       atomic.Bool
	// failedTurn is the turn the screen ended as failed while its hooks
	// still said it ran (see hookfail.go); failedHold is set while it holds.
	failedTurn string
	failedHold bool
	// relaunchedAt is when an action last restarted the agent.
	relaunchedAt time.Time
	// exits counts the times the hub saw the agent exit.
	exits atomic.Uint64
	// answered are the answers this process sent and the agent has not
	// recorded yet (answer_lock.go). Guarded by mu.
	answered map[string]sentAnswer
	// answering marks the items an answer is going to, true once one
	// closed meanwhile. Guarded by mu.
	answering map[string]bool
	// seen is when each question item still open was first published:
	// a hook that began to wait after it is not that question's. Guarded
	// by mu.
	seen map[string]time.Time
	// exit is what the agent's last exit ended (see exit.go); revive and
	// lateDone are what a batch owes once published (exit_keep.go).
	exit     *exitFence
	revive   []harness.Item
	lateDone bool
	// goneAt is when the hub was first seen saying the agent is gone, zero
	// while it runs; liveAt is when a live record was last mapped.
	goneAt time.Time
	liveAt time.Time
	// suggestion is the text the input line kept through a clear, with the
	// cursor before it: drawn by the harness, not typed (spec.Input
	// Suggestion). The next clear replaces it; it counts only while the
	// line reads exactly it with the cursor before it.
	suggestion string
	// statusModelFromState is the status block's model when the session's
	// state filled it in (no status line named one), so a later switch
	// replaces it.
	statusModelFromState string

	turn     string
	summaryT *time.Timer
	srcRows  map[string]map[string]bool // mission rows each section's source listed
	// sum mirrors the mission summary for readers that must not take mu
	// (the hub decorates sessions while holding its own lock).
	sum      atomic.Pointer[harness.Summary]
	pending  map[string]harness.Item // coalesced partial updates
	sentText map[string]string       // streaming item id -> the whole text subscribers hold
	lastPart map[string]time.Time
	needs    needsState
	seed     screenSeed
	// dialog is the title of the dialog the typing guard last reported.
	dialog string
	// settingUpUntil is the end of a sign-in started here: until then the
	// sources it changes are read again on each screen (see fetch).
	settingUpUntil time.Time
	// labels is what the model picker calls each model id (model_label.go).
	labels modelLabels
	// hooks keeps a hook-only session's hook records for a restart;
	// hookReplayed names the feeds whose records were replayed
	// (hookreplay.go).
	hooks        *hookStore
	hookReplayed map[string]bool
	// histSaid is how far the history was read when the observer was last
	// told (history_read.go); begun is set once the session is served.
	histSaid string
	begun    atomic.Bool
}

type queued struct {
	item harness.Item
}

type feedRun struct {
	mapped      mappedSource
	sampling    bool
	fileHistory source.FileHistory // used only by the current sampler

	name     string
	rendered string
	cancel   context.CancelFunc
	failures int
	// down are the capabilities this feed's failures took away, given
	// back when it delivers a record again.
	down []string
	// live: the feed delivered a record since this run started, so its
	// stream is connected. A run belongs to one endpoint: the session is
	// built again (and the run with it) when the agent is relaunched.
	live bool
	// stream: the feed is an SSE stream the agent serves, which can be
	// refused (dial) while the agent is not listening yet. refused: its
	// route answered with a status other than 200, so waiting for the
	// agent to listen will not help. Both die with the run.
	stream, refused bool
	// opened: its route answered 200 since this run started.
	opened bool
	// read: the feed delivered its first read (history_read.go); readErr
	// says why it could not, after failing again and again. past: its
	// runner says when its first read is delivered (readsPast).
	read, past bool
	readErr    string
	// tries counts the attempts to reach the source that failed before
	// it was ever read (harness.ReadFailed).
	tries int
	// cutGen is one more than the chat's convGen when the feed's last
	// replay was cut (harness.Record.Cut), else 0.
	cutGen uint64
}

func newSess(e *Engine, info session.Session) *sess {
	ctx, cancel := context.WithCancel(context.Background())
	s := &sess{
		e: e, id: info.ID, info: info, ctx: ctx, cancel: cancel, ready: make(chan struct{}),
		degraded: map[string]bool{}, mappers: map[string]harness.Mapper{}, feeds: map[string]*feedRun{},
		last: map[string]json.RawMessage{}, anchors: map[string]*harness.Anchor{},
		subs: map[harness.Subscriber]*subQueue{}, pending: map[string]harness.Item{}, lastPart: map[string]time.Time{}, sentText: map[string]string{},
	}
	if info.Managed {
		env := e.envFor(info)
		if ep, ok := e.endpointFor(info.ID); ok {
			if a := e.adapters[ep.adapter]; a != nil && a.matches(info.Agent, env.Argv) {
				s.ad = a
			}
		}
		if s.ad == nil {
			s.ad = e.adapterFor(info.Agent, info.Command, env)
		}
	}
	if s.ad == nil {
		close(s.ready)
		return s
	}
	s.env = e.envFor(info)
	harness.ApplyRoots(s.ad.Adapter.Adapter, &s.env)
	s.mission = newMission(s.missionCaps())
	return s
}

// missionCaps is the adapter's capabilities plus the Needs section every
// served session has: the screen detector's approvals and the engine's
// question rows reach the chat whatever the adapter declares, as the
// descriptor says too.
func (s *sess) missionCaps() []string {
	caps := s.ad.Capabilities
	if s.hasNeeds() && !harness.Has(caps, harness.CapNeedsApprovals) && !harness.Has(caps, harness.CapNeedsQuestions) {
		caps = append(slices.Clone(caps), harness.CapNeedsApprovals)
	}
	return caps
}

// begin starts the adapter once.
func (s *sess) begin() {
	s.begun.Store(true)
	if s.ad != nil {
		s.once.Do(func() {
			s.declareHookReaders(source.Hooks.Expect)
			go s.start()
		})
		return
	}
	// Nothing of an agent without an adapter is read: an observer is told
	// so once.
	s.once.Do(func() {
		s.mu.Lock()
		s.historyChangedLocked()
		s.mu.Unlock()
	})
}

// gateRetries are the pauses before asking a version command again after
// it failed to run. A loaded machine or a login PATH still being read can
// fail the first probe; one bad probe would otherwise leave the whole
// session in the terminal.
var gateRetries = []time.Duration{2 * time.Second, 8 * time.Second}

// checkGate runs the version gate, asking again after a transient failure.
func (s *sess) checkGate() gateResult {
	if ep, ok := s.e.endpointFor(s.id); ok && ep.recovered && ep.adapter == s.ad.Adapter.Adapter {
		return judgeVersion(ep.version, "", s.ad.Harness.Range)
	}
	for i := 0; ; i++ {
		ctx, cancel := context.WithTimeout(s.ctx, gateTimeout+time.Second)
		r := s.e.gate.check(ctx, s.ad, s.env)
		cancel()
		if !r.transient || i >= len(gateRetries) || s.ctx.Err() != nil {
			return r
		}
		select {
		case <-s.ctx.Done():
			return r
		case <-time.After(gateRetries[i]):
		}
		if s.e.cfg.LoginPath != nil {
			lctx, lcancel := context.WithTimeout(s.ctx, 5*time.Second)
			if p := s.e.cfg.LoginPath(lctx); p != "" {
				// A new map: readers that copied s.env keep the old one.
				s.mu.Lock()
				vars := make(map[string]string, len(s.env.Vars))
				for k, v := range s.env.Vars {
					vars[k] = v
				}
				vars[source.VarPath] = p
				s.env.Vars = vars
				s.mu.Unlock()
			}
			lcancel()
		}
	}
}

func (s *sess) start() {
	defer func() {
		close(s.ready)
		s.mu.Lock()
		s.historyChangedLocked()
		s.mu.Unlock()
	}()
	s.mu.Lock()
	s.historyChangedLocked() // loading, from the start
	s.mu.Unlock()
	r := s.checkGate()
	ahead := !r.ok && r.major && s.ad.Harness.Format != nil
	if ahead {
		r.ok, r.newer, r.reason = true, true, ""
	}
	fence := s.e.loadExitFence(s.id)
	s.mu.Lock()
	s.exit = fence
	s.version, s.gateOK, s.gateWhy = r.version, r.ok, r.reason
	s.untested = r.ok && r.newer
	s.formatWatch = s.untested && s.ad.Harness.Format != nil
	if !r.ok {
		if s.ctx.Err() == nil {
			source.Hooks.Forget(s.id)
		}
		for _, c := range s.ad.Capabilities {
			s.degraded[c] = true
		}
		s.mu.Unlock()
		if r.err != nil {
			s.e.cfg.Logf("harness: %s: %s (%v); the session shows the terminal", s.ad.Adapter.Adapter, r.reason, r.err)
		} else {
			s.e.cfg.Logf("harness: %s: %s; the session shows the terminal", s.ad.Adapter.Adapter, r.reason)
		}
		return
	}
	if r.newer {
		s.e.cfg.Logf("harness: %s: version %s is newer than the adapter was checked against (%s)", s.ad.Adapter.Adapter, r.version, s.ad.Harness.Range)
	}
	for _, name := range s.ad.feedOrder {
		mname := s.ad.Feeds[name].Mapper
		if _, ok := s.mappers[mname]; !ok {
			s.mappers[mname] = s.e.mapperFor(mname, s.mapperEnvLocked())
		}
	}
	if s.hasPaneMoverLocked() {
		go s.watchPane()
	}
	s.storeSummaryLocked()
	s.expectInitialReplayLocked()
	s.syncFeedsLocked()
	s.mu.Unlock()
	go s.seedAtStart()
	go s.resumeHistory()
	go s.resyncStateFeeds()
	if s.e.cfg.OnSummary != nil {
		s.e.cfg.OnSummary(s.id)
	}
	s.e.startBuiltins(s)
	// An exit the hub reported while the session was not yet served has
	// had no event since; one it never saw shows in the pane's process.
	// (No exit notice: the chat told of it when it happened.)
	s.mu.Lock()
	gone := agentGone(s.hubStatus())
	if gone {
		s.goneAt = s.e.cfg.Now()
		s.agentExitedLocked()
		s.setWorkingLocked(s.stateLocked()["working"] == "true")
	}
	at := s.goneAt
	s.mu.Unlock()
	if !gone {
		go s.checkRunStart()
	} else if c, ok := s.e.cfg.Approvals.(exitedApprovals); ok {
		c.AgentExited(s.ctx, s.id, at)
	}
}

func (s *sess) stop() {
	s.cancel()
	s.mu.Lock()
	for _, q := range s.subs {
		q.close()
	}
	s.subs = map[harness.Subscriber]*subQueue{}
	if s.summaryT != nil {
		s.summaryT.Stop()
	}
	s.mu.Unlock()
}

func (s *sess) waitReady(ctx context.Context) {
	select {
	case <-s.ready:
	case <-ctx.Done():
	case <-time.After(gateTimeout + 2*time.Second):
	}
}

func (s *sess) gateFailed() bool {
	select {
	case <-s.ready:
	default:
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.gateOK
}

func (s *sess) gateReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gateWhy
}

func (s *sess) degradedList() []string {
	out := []string{}
	for _, c := range s.ad.Capabilities {
		if s.degraded[c] {
			out = append(out, c)
		}
	}
	return out
}

// carry subscribes the subscribers of the session's previous run (a
// relaunch restarted it): items flow on as they did, the log and its epoch
// being the same, and a reset tells each to reopen for a fresh mission
// snapshot, since the new run builds its mission anew.
func (s *sess) carry(subs []harness.Subscriber) {
	if len(subs) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sub := range subs {
		select {
		case <-sub.Done():
			continue
		default:
		}
		if _, ok := s.subs[sub]; ok {
			continue
		}
		q := newSubQueue(sub, s.id, func() string { return s.e.log.Epoch(s.id) }, s.e.cfg.Now, func() { s.dropSub(sub) })
		s.subs[sub] = q
		q.release()
	}
	s.notifyLocked(harness.Notification{Kind: harness.NoteReset, Reason: "adapter"})
}

func (s *sess) dropSub(sub harness.Subscriber) {
	s.mu.Lock()
	q, ok := s.subs[sub]
	delete(s.subs, sub)
	s.mu.Unlock()
	if ok {
		q.close()
	}
}

// stateLocked merges the mappers' state in feed order: later non-empty
// values win, except working, which harness.MergeWorking decides, ORed
// with the hub's status.
func (s *sess) stateLocked() map[string]string {
	out, states := s.mapperStateLocked()
	working := harness.MergeWorking(states...)
	failed := s.turnFailedLocked(out["turn"], working)
	if failed {
		working = false // the screen ended a turn its hooks never closed
	}
	known := false
	for _, st := range states {
		if _, ok := st["working"]; ok {
			known = true
		}
	}
	now := s.e.cfg.Now()
	if known && s.feedWorking && !working {
		s.feedEndedAt = now
	}
	if known {
		s.feedWorking = working
	}
	// The hub follows the pane and settles seconds after the feed saw the
	// turn end; for a while after that end, the feed's word stands.
	feedEnded := known && !working && !s.feedEndedAt.IsZero() && now.Sub(s.feedEndedAt) < feedTrust
	status := s.hubStatus()
	switch {
	case agentGone(status):
		// A crashed or killed agent writes no turn end; its mappers would
		// say working forever.
		working = false
	case status == "working" && !s.holdingStopLocked(states) && !feedEnded && !failed && !s.e.menuKeysJustNow(s.id, now):
		// The hub calls a pane that keeps changing "working". Keys pressed
		// in a list for the phone change it too; that is not the agent.
		working = true
	}
	out["working"] = fmt.Sprint(working)
	out["idle"] = fmt.Sprint(!working)
	return out
}

// turnLocked reports whether the mappers see a turn running, and whether
// any of them reports one at all. Unlike stateLocked it leaves out the
// hub's status, which follows the pane and settles seconds after a turn
// ends.
func (s *sess) turnLocked() (working, known bool) {
	_, states := s.mapperStateLocked()
	for _, st := range states {
		if _, ok := st["working"]; ok {
			known = true
		}
	}
	return harness.MergeWorking(states...), known
}

// mapperStateLocked merges the mappers' state but working, and returns
// each mapper's state for harness.MergeWorking.
func (s *sess) mapperStateLocked() (map[string]string, []map[string]string) {
	out := map[string]string{}
	var states []map[string]string
	seen := map[string]bool{}
	for _, name := range s.ad.feedOrder {
		mname := s.ad.Feeds[name].Mapper
		if seen[mname] {
			continue
		}
		seen[mname] = true
		m := s.mappers[mname]
		if m == nil {
			continue
		}
		st := s.maskedLocked(mname, m.State())
		states = append(states, st)
		for k, v := range st {
			if k == "working" || k == harness.StateWorkingAt {
				continue
			}
			if v != "" {
				out[k] = v
			}
		}
	}
	s.seed.overlay(out)
	return out, states
}

// templateData is what adapter templates see.
func (s *sess) templateDataLocked(args map[string]any) map[string]any {
	data := map[string]any{}
	for k, v := range s.env.Vars {
		data[k] = v
	}
	data["state"] = stateAny(s.stateLocked())
	for k, v := range args {
		if _, taken := data[k]; taken || reservedVars[k] {
			// Phone input never replaces what the helper knows about
			// the session (its folder, endpoint, state).
			continue
		}
		data[k] = v
	}
	return data
}

// reservedVars are template names only the helper sets, even when a
// session has no value for them.
var reservedVars = map[string]bool{
	"home": true, "cwd": true, "cwd_key": true, "session": true, "created": true,
	"port": true, "socket": true, "path": true, "state": true, "endpoint": true, "tty": true,
}

var stateRef = regexp.MustCompile(`\.state\.([A-Za-z0-9_]+)`)

// syncFeedsLocked starts feeds whose templates can now render, and
// restarts a feed whose rendered block changed (a new transcript path).
func (s *sess) syncFeedsLocked() {
	state := s.stateLocked()
	data := s.templateDataLocked(nil)
	for _, name := range s.ad.feedOrder {
		f := s.ad.Feeds[name]
		raw, err := rawOf(f.Kinds)
		if err != nil {
			continue
		}
		ready := true
		for _, m := range stateRef.FindAllStringSubmatch(string(raw), -1) {
			if state[m[1]] == "" {
				ready = false
			}
		}
		run := s.feeds[name]
		if !ready {
			continue
		}
		rendered, err := RenderJSON(raw, data)
		if err != nil {
			s.e.cfg.Logf("harness: %s feed %s: %v", s.ad.Adapter.Adapter, name, err)
			continue
		}
		if run != nil && run.rendered == string(rendered) {
			continue
		}
		if run != nil {
			run.cancel()
			s.e.cfg.Logf("harness: %s feed %s restarts: its source changed", s.id, name)
		}
		ctx, cancel := context.WithCancel(s.ctx)
		run = &feedRun{name: name, rendered: string(rendered), cancel: cancel, stream: kindOf(f.Kinds) == spec.KindSSE}
		run.past = readsPast(kindOf(f.Kinds))
		run.read = !run.past
		r := run
		ctx = harness.WithFirstRead(ctx, func() {
			s.mu.Lock()
			s.feedReadLocked(r)
			s.mu.Unlock()
		})
		ctx = harness.WithReadFailed(ctx, func(error) {
			s.mu.Lock()
			s.feedTriedLocked(r)
			s.mu.Unlock()
		})
		if run.stream {
			ctx = httpsrc.WithAnswered(ctx, func(status int) {
				s.mu.Lock()
				r.refused = status != http.StatusOK
				r.opened = r.opened || !r.refused
				if s.feeds[r.name] == r {
					s.streamAnsweredLocked(r)
					if r.opened {
						s.feedReadLocked(r) // the agent is reached
					}
				}
				s.mu.Unlock()
			})
		}
		s.feeds[name] = run
		if f.Hook != nil {
			s.replayHooksLocked(name, f.Mapper)
		}
		go s.runFeed(ctx, run, harness.SourceSpec{Name: name, Kind: kindOf(f.Kinds), Raw: rendered}, f.Mapper)
	}
	s.historyChangedLocked()
}

// runFeed keeps one feed running, retrying with backoff. Missing files are
// waited for; three failures in a row degrade the feed's capabilities.
func (s *sess) runFeed(ctx context.Context, run *feedRun, spec harness.SourceSpec, mapper string) {
	r, ok := harness.LookupRunner(spec.Kind)
	if !ok {
		return
	}
	if f := s.e.cfg.BeforeFeed; f != nil {
		f(ctx, s.id, spec.Name, spec.Kind)
	}
	backoff := time.Second
	for {
		err := r.Watch(ctx, spec, s.env, func(rec harness.Record) { s.record(ctx, mapper, rec) })
		if ctx.Err() != nil || err == nil {
			return
		}
		missing := isNotExist(err)
		s.mu.Lock()
		if s.feeds[run.name] == run && ctx.Err() == nil {
			s.finishInitialReplayLocked(run.name)
		}
		if !missing {
			run.failures++
			if run.failures == 3 {
				s.e.cfg.Logf("harness: %s feed %s (%s) failed three times: %v", s.ad.Adapter.Adapter, spec.Name, s.ad.Feeds[spec.Name].Stability, err)
				run.down = feedCaps(spec.Kind)
				s.degradeLocked(run.down)
			}
		}
		if ctx.Err() == nil {
			s.feedFailedLocked(run, missing)
		}
		s.mu.Unlock()
		wait := backoff
		if missing {
			wait = time.Second
		} else if backoff < 10*time.Second {
			backoff *= 2
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func isNotExist(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "nothing matches"))
}

// feedCaps are the capabilities a failed feed of a kind takes down.
func feedCaps(kind string) []string {
	switch kind {
	case "statusline":
		return []string{harness.CapStatus, harness.CapUsage, harness.CapContext}
	case "hook":
		return nil
	}
	return []string{harness.CapHistory, harness.CapChatStream}
}

// recoverLocked gives back what a feed's failures took away once it
// delivers again: a feed that failed three times and then recovered would
// otherwise leave the chat off for the life of the session.
func (s *sess) recoverLocked(run *feedRun) {
	changed := false
	for _, c := range run.down {
		if s.degraded[c] {
			delete(s.degraded, c)
			changed = true
		}
	}
	run.down = nil
	if changed {
		s.e.cfg.Logf("harness: %s feed %s delivers again", s.ad.Adapter.Adapter, run.name)
		s.notifyLocked(harness.Notification{Kind: harness.NoteReset, Reason: "adapter"})
	}
}

func (s *sess) degradeLocked(caps []string) {
	changed := false
	for _, c := range caps {
		if harness.Has(s.ad.Capabilities, c) && !s.degraded[c] {
			s.degraded[c] = true
			changed = true
		}
	}
	if changed {
		s.notifyLocked(harness.Notification{Kind: harness.NoteReset, Reason: "adapter"})
	}
}

// record maps one record and publishes the result.
func (s *sess) record(ctx context.Context, mapper string, rec harness.Record) {
	if rec.Replay != nil {
		s.restore(ctx, mapper, rec)
		return
	}
	rec.Data = s.e.red.JSON(rec.Data)
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	if s.formatRefusesLocked(rec.Data) {
		return
	}
	if run := s.feeds[rec.Source]; run != nil {
		run.live = true
		if run.stream {
			s.feedReadLocked(run) // an event: the stream is open
		}
	}
	if s.heldForHistoryLocked(rec) {
		return
	}
	s.recordLocked(mapper, rec)
	s.wantHistoryLocked(mapper, rec.Source)
	s.historyChangedLocked()
}

// recordLocked maps one live record (already redacted) and publishes it.
func (s *sess) recordLocked(mapper string, rec harness.Record) {
	s.last[rec.Source] = rec.Data
	m := s.mappers[mapper]
	if m == nil {
		return
	}
	pre := replayMark(m)
	items, ops := safeMap(m, rec, s.e.cfg.Logf)
	if s.movedLocked() {
		m = s.startOverLocked(mapper)
		if h := s.hookStoreLocked(); h != nil {
			h.remove(false) // the stored chat is the old conversation's
		}
		pre = replayMark(m)
		items, ops = safeMap(m, rec, s.e.cfg.Logf)
		s.movedLocked()
	} else {
		s.followedLocked() // before publishing: the record's items are the new conversation's
	}
	s.mappedLocked(rec)
	s.keepHookLocked(rec, pre, replayMark(m))
	s.liveAt = s.e.cfg.Now()
	s.noteLiveRunLocked(items)
	s.liftMaskLocked(mapper, m, items)
	s.warnPlanLocked(m)
	s.publishMappedLocked(items, ops)
	if s.needs.hint {
		s.hookFiredLocked()
	}
	s.afterRecordLocked()
	if run := s.feeds[rec.Source]; run != nil {
		run.failures = 0
		s.recoverLocked(run)
	}
}

// warnPlanLocked logs once per session that the mapper met a todo or plan
// call it could not read. It names the adapter and the agent's version and
// nothing the agent wrote.
func (s *sess) warnPlanLocked(m harness.Mapper) {
	w, ok := m.(harness.PlanWatcher)
	if !ok || s.planWarned || !w.PlanUnrecognised() {
		return
	}
	s.planWarned = true
	ver := s.version
	if ver == "" {
		ver = "unknown"
	}
	s.e.cfg.Logf("harness: unrecognised todo format (adapter %s, agent version %s)", s.ad.Adapter.Adapter, ver)
}

func safeMap(m harness.Mapper, rec harness.Record, logf func(string, ...any)) (items []harness.Item, ops []harness.Op) {
	defer func() {
		if r := recover(); r != nil {
			logf("harness: mapper %s panicked on a %s record: %v", m.Name(), rec.Source, r)
			items, ops = nil, nil
		}
	}()
	return m.Map(rec)
}

// afterRecordLocked reacts to state changes: feeds that depend on state,
// the working flag, the queue.
func (s *sess) afterRecordLocked() {
	s.syncFeedsLocked()
	st := s.stateLocked()
	s.followedLocked()
	if t := st["turn"]; t != "" {
		if t != s.turn {
			s.forgetSuggestionLocked() // a new turn brings a new prediction
		}
		s.turn = t
	}
	s.setWorkingLocked(st["working"] == "true")
	s.refreshStatusLocked()
}

// feedTrust is how long a turn end the feed reported outweighs the hub's
// lingering "working" (the pane settles 6-10 s after a turn ends).
const feedTrust = 20 * time.Second

// turnSettle is how long after a turn ends its done push and its
// missing-reply check wait: the pane can say idle seconds before the
// feed's records of the reply arrive (omp writes its session file late).
var turnSettle = 6 * time.Second

// afterTurnLocked runs the done push and the missing-reply check once
// the turn's records had time to arrive, unless a new turn began.
func (s *sess) afterTurnLocked() {
	if s.e.cfg.Done == nil && !s.awaitReply {
		return
	}
	// A prompt sent after this turn ended (one queued behind it) starts a
	// turn of its own, and that turn's end judges it.
	ends := s.turnEnds
	time.AfterFunc(s.e.scaled(turnSettle), func() {
		// The screen is read before the lock: it may say why no reply came.
		screen := s.screenNow()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.working || s.ctx == nil || s.ctx.Err() != nil {
			return
		}
		s.doneLocked()
		if s.awaitEnds < ends {
			s.replyMissingLocked(screen)
		}
	})
}

// doneLocked reports a finished turn with the last reply's text, unless
// the session's hooks are delivering (they send their own Stop "done").
// An adapter's hook feed alone is not enough: Codex 0.167 runs hooks only
// once the user trusts them, and hooks may not be installed at all.
func (s *sess) doneLocked() {
	if agentGone(s.hubStatus()) {
		return
	}
	s.finishedLocked()
}

// finishedLocked sends the done push; doneLocked decides whether the turn
// finished, or keepEndedLocked for a turn whose end came after the exit.
func (s *sess) finishedLocked() {
	if s.e.cfg.Done == nil || s.needsOpenLocked() {
		// A turn that "ended" while a question or approval waits is
		// waiting on the user, not done.
		return
	}
	for name, f := range s.ad.Feeds {
		if f.Hook != nil && s.last[name] != nil {
			return
		}
	}
	recent, _, _ := s.e.log.Since(s.id, 0, 50)
	body := ""
	for i := len(recent) - 1; i >= 0; i-- {
		it := recent[i]
		if it.Kind == harness.KindUser {
			break // only this turn's reply
		}
		if it.Kind == harness.KindAssistant && it.Assistant != nil && it.Parent == "" {
			body = clipRunes(strings.TrimSpace(it.Assistant.Text), wire.MaxBody)
			break
		}
	}
	id, title := s.id, s.ad.Name+" finished"
	go s.e.cfg.Done(id, title, body)
}

// replyMissingLocked runs when a turn ends: if the phone's prompt got
// nothing back (no reply, tool, notice or question), say so in the chat.
// Seen on OpenCode with its model server down and on Vibe: the turn ran,
// ended, and the chat showed the prompt and nothing else.
//
// When the pane shows an error the agent printed ("litellm.APIConnectionError:
// …", "Please answer with one of: …"), the notice carries it and its reason.
func (s *sess) replyMissingLocked(screen string) {
	if !s.awaitReply || !harness.Has(s.ad.Capabilities, harness.CapChat) || agentGone(s.hubStatus()) {
		return
	}
	s.awaitReply = false
	now := s.e.cfg.Now()
	notice := &harness.NoticeBody{Level: "error", Code: harness.NoticeError,
		Text: s.ad.Name + " ended the turn without a reply. The terminal may show why."}
	if line, ok := screenError(screen, s.awaitText); ok {
		notice = harness.ErrorNotice(harness.ClassifyError(line), line)
	}
	s.publishLocked([]harness.Item{{ID: fmt.Sprintf("noreply-%d", now.UnixMilli()), TurnID: s.turn, Kind: harness.KindNotice, At: now,
		Notice: notice}}, nil)
}

// hubStatus is the hub's status for the session, "" when unknown.
func (s *sess) hubStatus() string {
	if st := s.e.cfg.Status; st != nil {
		return st(s.id)
	}
	return ""
}

// agentGone reports whether a hub status says the agent process exited.
func agentGone(status string) bool {
	return status == wire.StatusEnded || status == wire.StatusFailed || status == "exited"
}

func (s *sess) setWorkingLocked(w bool) {
	was := s.working
	s.working = w
	if d := s.mission.setWorking(w); d != nil {
		s.missionDeltaLocked(d)
	}
	if was && !w && !s.restoring {
		s.turnEnds++
		s.closeIdleLocked()
		if !agentGone(s.hubStatus()) {
			// An agent that exited did not finish: no done push.
			s.afterTurnLocked()
		}
		s.e.turnEnded(s)
		s.drainLocked()
		go s.seedFromScreen(seedSettle)
	}
}

// stateFeedEvery is how often feeds whose path comes from state are checked
// while no record arrives: an agent can switch its session file while idle
// (omp's /resume writes nothing until the next turn).
var stateFeedEvery = 2 * time.Second

// resyncStateFeeds re-renders state-dependent feeds until the session stops,
// so a session file the agent switched to is followed without a record.
func (s *sess) resyncStateFeeds() {
	if !s.hasStateFeeds() {
		return
	}
	t := time.NewTicker(stateFeedEvery)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		if s.gateOK {
			s.syncFeedsLocked()
		}
		s.mu.Unlock()
	}
}

// hasStateFeeds reports whether any feed's block refers to state.
func (s *sess) hasStateFeeds() bool {
	for _, name := range s.ad.feedOrder {
		if raw, err := rawOf(s.ad.Feeds[name].Kinds); err == nil && stateRef.Match(raw) {
			return true
		}
	}
	return false
}
