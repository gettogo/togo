package engine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"

	"github.com/gettogo/togo/helper/internal/harness"
	"github.com/gettogo/togo/helper/internal/harness/source"
	"github.com/gettogo/togo/helper/internal/harness/source/httpsrc"
	"github.com/gettogo/togo/helper/internal/harness/source/rpc"
	"github.com/gettogo/togo/helper/internal/harness/spec"
)

// Bound outstanding probes too. A filesystem call on a stalled mount may
// outlive the caller even after its context expires.
var endSlots = make(chan struct{}, 8)

// SourceEnd samples an already running session without starting, resuming
// or advancing it. The caller must still check the writer's binding before
// I/O. An unavailable boundary cannot support proof of delivery.
func (e *Engine) SourceEnd(ctx context.Context, id string) (source.End, error) {
	return boundedProbe(ctx, func(ctx context.Context) (source.End, error) { return e.sourceEnd(ctx, id) })
}

func boundedProbe[T any](ctx context.Context, read func(context.Context) (T, error)) (T, error) {
	var zero T
	type endResult struct {
		mark T
		err  error
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	select {
	case endSlots <- struct{}{}:
	default:
		return zero, source.ErrNoEnd
	}
	done := make(chan endResult, 1)
	go func() {
		defer func() { <-endSlots }()
		mark, err := read(ctx)
		done <- endResult{mark, err}
	}()
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case result := <-done:
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		return result.mark, result.err
	}
}

func (e *Engine) sourceEnd(ctx context.Context, id string) (source.End, error) {
	e.mu.Lock()
	s := e.sessions[id]
	e.mu.Unlock()
	if s == nil {
		return source.End{}, source.ErrNoEnd
	}
	s.mu.Lock()
	target, ok := s.sourceTargetLocked()
	s.mu.Unlock()
	if !ok {
		return source.End{}, source.ErrNoEnd
	}
	defer func() {
		s.mu.Lock()
		target.run.sampling = false
		s.mu.Unlock()
	}()
	if ctx.Err() != nil {
		return source.End{}, ctx.Err()
	}
	mark, err := target.sample(ctx)
	if err != nil {
		return source.End{}, source.ErrNoEnd
	}
	s.mu.Lock()
	valid := s.ctx.Err() == nil && s.convGen == target.generation && s.conv == target.conv &&
		s.feeds[target.feed] == target.run && target.run.mapped.path == target.read.path
	if target.agent == "claude" && target.read.path == "" {
		valid = valid && bytes.Equal(s.last["hooks"], target.hook)
	}
	s.mu.Unlock()
	e.mu.Lock()
	current := e.sessions[id] == s
	e.mu.Unlock()
	if !valid || !current {
		return source.End{}, source.ErrNoEnd
	}
	mark.Feed = target.feed
	return mark, nil
}

// ReadPast reports whether the chat has read the agent's file past a proven
// prompt, and whether that is still the file the prompt was proven in.
func (t *PromptTarget) ReadPast(ctx context.Context, a source.PromptAnchor, got source.PromptIntake) (read, same bool) {
	end, err := t.s.e.SourceEnd(ctx, t.s.id)
	if err != nil {
		return false, true // no answer this time
	}
	same = end.Feed == a.Feed && end.Conversation == got.Native && (a.FileKey == "" || end.FileKey == a.FileKey) &&
		(!a.MissingAt.IsZero() || end.Identity == a.Identity)
	return same && end.Read.Position >= got.Position, same
}

type sourceTarget struct {
	agent, feed, conv string
	generation        uint64
	env               harness.Env
	run               *feedRun
	read              mappedSource
	hook              json.RawMessage
}

// SupportsSourceEnd reports adapter support, independent of whether a
// particular session can be sampled at this instant.
func SupportsSourceEnd(agent string) bool { return sourceFeed(agent) != "" }

func sourceFeed(agent string) string {
	switch agent {
	case "pi":
		return "session"
	case "claude":
		return "transcript"
	case "crush":
		return "chat"
	case "codex":
		return "appserver"
	case "opencode", "opencode2":
		return "events"
	default:
		return ""
	}
}

func (s *sess) sourceTargetLocked() (sourceTarget, bool) {
	var target sourceTarget
	if s.ctx.Err() != nil || !s.gateOK || s.ad == nil || s.ad.origin != "built-in" {
		return target, false
	}
	agent := s.ad.Adapter.Adapter
	feed := sourceFeed(agent)
	if feed == "" {
		return target, false
	}
	run := s.feeds[feed]
	if run == nil || run.sampling {
		return target, false
	}
	run.sampling = true
	return sourceTarget{agent: agent, feed: feed, conv: s.conv, generation: s.convGen, env: s.recordsEnvLocked(), run: run, read: s.progressLocked(feed, run), hook: s.last["hooks"]}, true
}

func (t sourceTarget) sample(ctx context.Context) (source.End, error) {
	if t.agent == "crush" {
		// Crush names the selected session in the rendered chat query, even
		// when it has no conversation state key.
		var q spec.SQLite
		if json.Unmarshal([]byte(t.run.rendered), &q) != nil || q.Params["sid"] == "" {
			return source.End{}, source.ErrNoEnd
		}
		mapped := ""
		if t.read.conv == q.Params["sid"] {
			mapped = t.read.cursor.Native
		}
		return source.CrushEnd(ctx, t.env, q.Path, q.Params["sid"], mapped)
	}
	if t.agent == "claude" && t.read.path == "" {
		path, id := t.announcedTranscript()
		if path == "" || (t.conv != "" && t.conv != id) {
			return source.End{}, source.ErrNoEnd
		}
		t.conv, t.read.path = id, path
	}
	if !conversationID.MatchString(t.conv) || t.conv == "." || t.conv == ".." {
		return source.End{}, source.ErrNoEnd
	}
	if t.agent == "pi" || t.agent == "claude" {
		if t.read.path == "" {
			return source.End{}, source.ErrNoEnd
		}
		m, err := t.run.fileHistory.TranscriptEnd(t.env, t.read.path, t.read.file)
		m.Conversation = t.conv
		return m, err
	}
	var c source.Cursor
	var err error
	if t.agent == "codex" {
		c, err = rpc.Default.ThreadEnd(ctx, t.env.Endpoint, t.conv)
	} else {
		c.Native, err = httpsrc.MessagesEnd(ctx, t.env, t.conv, t.agent == "opencode2")
	}
	if err != nil {
		return source.End{}, err
	}
	identity := fmt.Sprintf("%x", sha256.Sum256([]byte(t.agent+"/"+t.conv)))
	mark := source.End{Identity: identity, Conversation: t.conv, Cursor: c, Empty: c.Native == ""}
	if t.read.conv == t.conv {
		mark.Read = t.read.cursor
	}
	return mark, nil
}
