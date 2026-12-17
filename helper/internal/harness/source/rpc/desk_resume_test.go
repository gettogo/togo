package rpc

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

var deskTestTime = time.Unix(100, 0)

func deskThreadEvent(method, id string) Message {
	return Message{Method: method, Params: json.RawMessage(`{"threadId":"` + id + `"}`)}
}

func deskTestThreads(sawStart bool) *threads {
	tr := newThreads()
	for _, id := range []string{"alpha", "beta"} {
		thread := `{"thread":{"id":"` + id + `","parentThreadId":null,"ephemeral":false}}`
		if sawStart {
			tr.observeDesk(Message{Method: "thread/started", Params: json.RawMessage(thread)}, deskTestTime)
		}
		tr.joined(json.RawMessage(thread), true)
	}
	return tr
}

func TestDeskResumeIgnoresOwnClearInBothOrders(t *testing.T) {
	for _, order := range []string{"before reply", "after reply"} {
		t.Run(order, func(t *testing.T) {
			tr := deskTestThreads(true)
			end := tr.ownResume("alpha")
			clear := deskThreadEvent(methodGoalCleared, "alpha")
			if order == "after reply" {
				end(deskTestTime, true)
			}
			if hint := tr.observeDesk(clear, deskTestTime.Add(time.Millisecond)); hint != "" {
				t.Fatalf("own resume moved to %q", hint)
			}
			if order == "before reply" {
				end(deskTestTime.Add(2*time.Millisecond), true)
			}
			if hint := tr.observeDesk(clear, deskTestTime.Add(time.Second)); hint != "alpha" {
				t.Fatalf("desk resume after our own finished moved to %q", hint)
			}
		})
	}
}

func TestDeskResumeRemainsEligibleAfterServerRejectsAnEarlyJoin(t *testing.T) {
	socket := filepath.Join(socketDir(t), "s.sock")
	server := startFake(t, socket)
	server.mu.Lock()
	server.handle = func(method string, params json.RawMessage) (any, *Error) {
		return nil, &Error{Code: -32600, Message: "no rollout found"}
	}
	server.mu.Unlock()
	transport, err := DialUnix(context.Background(), socket)
	if err != nil {
		t.Fatal(err)
	}
	conn := NewConn(transport, Handler{})
	t.Cleanup(func() { conn.Close() })
	tr := deskTestThreads(true)
	var rejected *Error
	if _, err := callResume(context.Background(), conn, "alpha", tr, func(json.RawMessage) {}); !errors.As(err, &rejected) {
		t.Fatalf("want a server reply, got %v", err)
	}
	clear := deskThreadEvent(methodGoalCleared, "alpha")
	if hint := tr.observeDesk(clear, time.Now().Add(resumeEchoWindow+time.Second)); hint != "alpha" {
		t.Fatalf("an early rejection disabled a subsequent desk resume, hint %q", hint)
	}
}

func TestDeskResumeIgnoresClearsWithoutEvidence(t *testing.T) {
	for _, reason := range []string{"goal", "connection opened late", "closed", "unanswered resume", "already followed", "unknown", "ephemeral", "subagent"} {
		t.Run(reason, func(t *testing.T) {
			tr := deskTestThreads(reason != "connection opened late")
			id := "alpha"
			switch reason {
			case "goal":
				tr.observeDesk(deskThreadEvent(methodGoalUpdated, id), deskTestTime)
			case "closed":
				tr.observeDesk(deskThreadEvent("thread/closed", id), deskTestTime)
			case "unanswered resume":
				tr.ownResume(id)(deskTestTime, false)
			case "already followed":
				id = "beta"
			case "unknown", "ephemeral", "subagent":
				id = reason
				if reason != "unknown" {
					thread := `{"thread":{"id":"ephemeral","parentThreadId":null,"ephemeral":true}}`
					if reason == "subagent" {
						thread = `{"thread":{"id":"subagent","parentThreadId":"beta","ephemeral":false}}`
					}
					tr.observeDesk(Message{Method: "thread/started", Params: json.RawMessage(thread)}, deskTestTime)
					tr.joined(json.RawMessage(thread), true)
				}
			}
			if hint := tr.observeDesk(deskThreadEvent(methodGoalCleared, id), deskTestTime.Add(time.Second)); hint != "" {
				t.Fatalf("unexpected desk resume of %q", hint)
			}
		})
	}
}

func TestDeskResumeDiscardsAResultIfTheFollowedThreadHasStartedWorking(t *testing.T) {
	tr := deskTestThreads(true)
	move := tr.claimDesk("alpha", "beta")
	if move == nil {
		t.Fatal("an idle thread refused a desk resume")
	}
	tr.observeDesk(deskThreadEvent("turn/started", "beta"), deskTestTime)
	if tr.takeDesk(move, "beta", true) || tr.claimDesk("alpha", "beta") != nil {
		t.Fatal("a desk hint changed the followed thread while it was working")
	}
}

func TestDeskResumeDiscardsASupersededResult(t *testing.T) {
	tr := deskTestThreads(true)
	first := tr.claimDesk("alpha", "beta")
	if first == nil {
		t.Fatal("the desk resume was refused")
	}
	tr.joined(json.RawMessage(`{"thread":{"id":"new-conversation"}}`), true)
	if tr.takeDesk(first, "new-conversation", true) {
		t.Fatal("a desk hint replaced a newer conversation")
	}
}

func TestDeskResumeDiscardsPendingMoveAfterAnotherWarmResume(t *testing.T) {
	tr := deskTestThreads(true)
	gamma := json.RawMessage(`{"thread":{"id":"gamma","parentThreadId":null,"ephemeral":false}}`)
	tr.observeDesk(Message{Method: "thread/started", Params: gamma}, deskTestTime)
	tr.joined(gamma, false)
	first := tr.claimDesk("alpha", "beta")
	if first == nil {
		t.Fatal("the first desk resume was refused")
	}
	hint := tr.observeDesk(deskThreadEvent(methodGoalCleared, "gamma"), deskTestTime)
	if hint != "gamma" || tr.claimDesk(hint, "beta") != nil {
		t.Fatal("the second desk resume must be seen without starting a parallel join")
	}
	if tr.takeDesk(first, "beta", true) {
		t.Fatal("the first resume moved the chat after the desk resumed gamma")
	}
}

func TestDeskResumeDiscardsPendingMoveWhenANewTopLevelThreadStarts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		thread json.RawMessage
		keep   bool
	}{
		{"top level", json.RawMessage(`{"thread":{"id":"new","parentThreadId":null,"ephemeral":false}}`), false},
		{"ephemeral", json.RawMessage(`{"thread":{"id":"title","parentThreadId":null,"ephemeral":true}}`), true},
		{"subagent", json.RawMessage(`{"thread":{"id":"child","parentThreadId":"beta","ephemeral":false}}`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tr := deskTestThreads(true)
			first := tr.claimDesk("alpha", "beta")
			if first == nil {
				t.Fatal("the desk resume was refused")
			}
			tr.observeDesk(Message{Method: "thread/started", Params: tc.thread}, deskTestTime)
			if kept := tr.takeDesk(first, "beta", true); kept != tc.keep {
				t.Fatalf("applied the pending move = %t, want %t", kept, tc.keep)
			}
		})
	}
}
