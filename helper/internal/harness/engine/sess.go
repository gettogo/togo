package engine

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/session"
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
	// unread is the last proven prompt until the chat has read its turn.
	unread *unreadPrompt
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
	// background: served for its stream alone (ServeStream); asked closes
	// when a client asks for it, and its history then waits for no other.
	background atomic.Bool
	asked      chan struct{}
	askOnce    sync.Once
	histGate   historyGate // a read waiting for its stream (history_stream.go)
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
	// said is the turn last called done from the agent's own event stream
	// (turn_said.go).
	said saidTurn
	// drifts counts the losses of the stream in the middle of a turn.
	drifts uint64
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
	// asksSeen outlives the conversation: an answer can too (reused_ask.go).
	asksSeen map[string]askSeen
	// answering marks the items an answer is going to, true once one
	// closed meanwhile. Guarded by mu.
	answering map[string]bool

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
	sum       atomic.Pointer[harness.Summary]
	pending   map[string]harness.Item // coalesced partial updates
	sentText  map[string]string       // streaming item id -> the whole text subscribers hold
	lastPart  map[string]time.Time
	needs     needsState
	calls     map[string]openCall // shell calls without a result (callplace.go)
	callsHeld bool                // changed while restoring, not told yet
	seed      screenSeed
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
	// told (history_read.go); titleSaid is the conversation and agent's
	// title it was last told (observe.go); begun is set once the session is served.
	histSaid, titleSaid string
	begun               atomic.Bool
	// recordsDir is where the agent's records are looked for when the
	// session's folder could not be told as it was first seen (Config
	// RecordsDir); "" otherwise. Set once, before the session is served.
	recordsDir string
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

// newSess builds a session on ctx, its own context, which cancel ends: its
// look-ups end with the session or the helper, never with the request that
// found it.
func newSess(ctx context.Context, cancel context.CancelFunc, e *Engine, info session.Session) *sess {
	s := &sess{
		e: e, id: info.ID, info: info, ctx: ctx, cancel: cancel, ready: make(chan struct{}), asked: make(chan struct{}),
		degraded: map[string]bool{}, mappers: map[string]harness.Mapper{}, feeds: map[string]*feedRun{},
		last: map[string]json.RawMessage{}, anchors: map[string]*harness.Anchor{},
		subs: map[harness.Subscriber]*subQueue{}, pending: map[string]harness.Item{}, lastPart: map[string]time.Time{}, sentText: map[string]string{},
	}
	if info.Managed {
		env := e.envFor(ctx, info)
		// The endpoint of the running agent decides the adapter, and the
		// environment, which may be from before it could be restored, goes
		// with it.
		fromEndpoint := func() bool {
			ep, ok := e.endpointFor(ctx, info.ID)
			if !ok {
				return false
			}
			e.setEndpoint(&env, info.ID, ep)
			if a := e.adapters[ep.adapter]; a != nil && a.matches(info.Agent, env.Argv) {
				s.ad = a
			}
			return true
		}
		found := fromEndpoint()
		if s.ad == nil {
			installed := e.adapterFor(ctx, info.Agent, info.Command, env)
			// The program installed now can be another version than the one
			// that runs: look once more before it decides.
			if !found {
				fromEndpoint()
			}
			if s.ad == nil {
				s.ad = installed
			}
		}
		if s.ad != nil {
			s.env = env
		}
	}
	if s.ad == nil {
		close(s.ready)
		return s
	}
	harness.ApplyRoots(s.ad.Adapter.Adapter, &s.env)
	if e.cfg.RecordsDir != nil && info.Managed {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		s.recordsDir = e.firstRecordsDir(ctx, info, s.env.Vars[source.VarPanePath])
		cancel()
	}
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
