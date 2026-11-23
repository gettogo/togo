package e2ehost

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gettogo/togo/helper/internal/standin"
)

// startStoryHost starts a host with the stand-in as agent, its clock sped up
// by scale, and a session of that agent.
func startStoryHost(t *testing.T, agent string, scale float64) (*Host, string) {
	t.Helper()
	opt := Options{StandinBin: buildCommand(t, "togo-standin"), StandinTimeScale: scale}
	h, _ := startHostOpts(t, opt)
	out := h.api(t, "POST", "/session", `{"agent":"`+agent+`","name":"story"}`)
	var id string
	json.Unmarshal(out["id"], &id)
	if !strings.HasPrefix(id, "s_") {
		t.Fatalf("session id = %q", id)
	}
	return h, id
}

func assistantText(items []chatItem) (text string, partial, found bool) {
	for _, it := range items {
		if it.Assistant != nil {
			return it.Assistant.Text, it.Assistant.Partial, true
		}
	}
	return "", false, false
}

func toolsOf(items []chatItem) []chatItem {
	var out []chatItem
	for _, it := range items {
		if it.Tool != nil {
			out = append(out, it)
		}
	}
	return out
}

// STORY through the real helper: the chat ends up with the reasoning, three
// tools done and one reply holding the list, the code block and the table.
// OpenCode streams the reply, so a read part way sees it partial and growing;
// omp writes whole records, so its reply arrives at once.
func TestStandinStoryPlaysALongTurn(t *testing.T) {
	for _, agent := range []string{"opencode", "omp"} {
		t.Run(agent, func(t *testing.T) {
			h, id := startStoryHost(t, agent, 4) // 24 s of story in 6 s
			c := appConnection(t, h)
			chat(t, c, id)
			const prompt = "STORY\nExplain the retry change."
			send(c, id, prompt)

			var lens []int
			sawRunning := false
			waitUntil(t, "the turn to end with its reply", func() bool {
				items := chat(t, c, id)
				for _, it := range toolsOf(items) {
					sawRunning = sawRunning || it.Tool.State == "running"
				}
				if text, partial, ok := assistantText(items); ok && partial {
					if n := len(lens); n == 0 || len(text) > lens[n-1] {
						lens = append(lens, len(text))
					}
				}
				_, partial, ok := assistantText(items)
				return ok && !partial && !turnRunning(items)
			})
			items := chat(t, c, id)

			if u := holds(items, "user", prompt); u == nil || u.User.Source != "phone" {
				t.Errorf("the prompt is not in the chat from the phone: %+v", u)
			}
			var think *chatItem
			for i, it := range items {
				if it.Thinking != nil {
					think = &items[i]
				}
			}
			if think == nil || len(strings.Fields(think.Thinking.Text)) < 30 {
				t.Errorf("reasoning = %+v", think)
			}
			tools := toolsOf(items)
			if len(tools) != 3 {
				t.Fatalf("%d tool items, want 3: %+v", len(tools), tools)
			}
			for i, want := range []string{"read", "shell", "edit"} {
				if tools[i].Tool.State != "ok" {
					t.Errorf("tool %d is %s, want ok", i, tools[i].Tool.State)
				}
				if got := tools[i].Tool.Name; got != want && !(want == "shell" && got == "bash") {
					t.Errorf("tool %d is %s, want %s", i, got, want)
				}
			}
			if n := len(strings.Split(strings.TrimSpace(tools[0].Tool.Output), "\n")); n < 30 {
				t.Errorf("the file read shows %d lines", n)
			}
			if !strings.Contains(tools[1].Tool.Output, "PASS") || !strings.Contains(tools[2].Tool.Output, "@@") {
				t.Errorf("tool outputs: %q / %q", tools[1].Tool.Output, tools[2].Tool.Output)
			}
			text, _, _ := assistantText(items)
			for _, want := range []string{"\n- ", "```go\n", "| Retry | Base delay | Longest wait |"} {
				if !strings.Contains(text, want) {
					t.Errorf("the reply lacks %q", want)
				}
			}
			if !sawRunning {
				t.Error("no tool was seen running")
			}
			switch agent {
			case "opencode":
				if len(lens) < 2 {
					t.Errorf("the reply was not seen growing: lengths %v", lens)
				}
			case "omp":
				if len(lens) != 0 {
					t.Errorf("omp's reply was seen in pieces: %v", lens)
				}
			}
		})
	}
}

// STORY n sets the turn's length: at real speed STORY 6 is not over after a
// second, and at 20 times speed it is over in well under it.
func TestStandinStoryTakesItsTime(t *testing.T) {
	h, id := startStoryHost(t, "opencode", 8) // STORY 16 takes 2 s
	c := appConnection(t, h)
	chat(t, c, id)
	start := time.Now()
	send(c, id, "STORY 16")
	waitUntil(t, "the turn to start", func() bool { return turnRunning(chat(t, c, id)) })
	waitUntil(t, "the turn to end", func() bool {
		_, partial, ok := assistantText(chat(t, c, id))
		return ok && !partial
	})
	if took := time.Since(start); took < 1500*time.Millisecond || took > 8*time.Second {
		t.Errorf("STORY 16 at 8 times speed took %v, want about 2s", took)
	}
}

// After /agent/seed the chat holds the earlier turns, in order, finished.
func TestAgentSeedWritesEarlierTurns(t *testing.T) {
	for _, agent := range []string{"opencode", "omp"} {
		t.Run(agent, func(t *testing.T) {
			h, id := startStoryHost(t, agent, 1)
			h.api(t, "POST", "/agent/seed", `{"session":"`+id+`","turns":20}`)
			c := appConnection(t, h)
			want := standin.SeedPrompts(20)
			var got []string
			waitUntil(t, "the history in the chat, in order", func() bool {
				items := chat(t, c, id)
				got = got[:0]
				for _, it := range items {
					if it.User != nil {
						got = append(got, it.User.Text)
					}
				}
				return slices.Equal(got, want) && !turnRunning(items)
			})
			items := chat(t, c, id)
			replies := 0
			for _, it := range items {
				if it.Assistant != nil && !it.Assistant.Partial {
					replies++
				}
			}
			if replies != 20 {
				t.Errorf("%d replies, want 20", replies)
			}
			// A prompt after the history is answered in the same conversation.
			send(c, id, "after the seed")
			waitUntil(t, "the echo", func() bool { return holds(chat(t, c, id), "assistant", "Echo: after the seed") != nil })
		})
	}
}

func TestOpenCodeSeedKeepsEarlierSessionsSeparate(t *testing.T) {
	h, first := startStoryHost(t, "opencode", 1)
	c := appConnection(t, h)
	chat(t, c, first)
	send(c, first, "RUN: pwd")
	approval := waitPending(t, c, first)

	var second string
	created := h.api(t, "POST", "/session", `{"agent":"opencode","name":"next seeded chat"}`)
	if err := json.Unmarshal(created["id"], &second); err != nil || second == "" {
		t.Fatalf("second session ID = %q, error %v", second, err)
	}
	h.api(t, "POST", "/agent/seed", `{"session":"`+second+`","turns":30}`)

	want := standin.SeedPrompts(30)
	waitUntil(t, "the second session's complete seed", func() bool {
		var prompts []string
		for _, item := range chat(t, c, second) {
			if item.User != nil {
				prompts = append(prompts, item.User.Text)
			}
		}
		return slices.Equal(prompts, want)
	})
	if p := pending(c, second); len(p) != 0 {
		t.Fatalf("the seeded chat inherited another session's approval: %+v", p)
	}
	if p := pending(c, first); len(p) != 1 || p[0].RequestID != approval.RequestID {
		t.Fatalf("the first session lost its own approval: %+v", p)
	}
}

func TestAgentSeedRefusesBadInput(t *testing.T) {
	h, id := startStoryHost(t, "omp", 1)
	for body, want := range map[string]int{
		`{"session":"` + id + `","turns":0}`:  400,
		`{"session":"` + id + `","turns":41}`: 400,
		`{"session":"` + id + `","turns":-1}`: 400,
		`{"session":"../x","turns":3}`:        400,
		`not json`:                            400,
		`{"session":"s_nosuch0","turns":3}`:   404,
	} {
		if status, _ := h.ctlDo(t, "POST", "/agent/seed", body, h.contract.Control.Token); status != want {
			t.Errorf("POST /agent/seed %s = %d, want %d", body, status, want)
		}
	}
	if status, _ := h.ctlDo(t, "POST", "/agent/seed", `{"session":"`+id+`","turns":3}`, "wrong"); status != 401 {
		t.Errorf("wrong token = %d", status)
	}
}

// An interrupt stops a STORY of OpenCode where it is: the turn ends, the
// reply is never written, and the next prompt is answered.
func TestStandinStoryCanBeInterrupted(t *testing.T) {
	h, id := startStoryHost(t, "opencode", 4)
	c := appConnection(t, h)
	chat(t, c, id)
	send(c, id, "STORY 60")
	waitUntil(t, "a tool step to run", func() bool {
		for _, it := range toolsOf(chat(t, c, id)) {
			if it.Tool.State == "running" {
				return true
			}
		}
		return false
	})
	var res json.RawMessage
	c.call("harness.interrupt", map[string]any{"id": id}, &res)
	waitUntil(t, "the turn to end", func() bool { return !turnRunning(chat(t, c, id)) })
	if text, _, ok := assistantText(chat(t, c, id)); ok {
		t.Errorf("an interrupted turn has a reply: %q", text)
	}
	send(c, id, "after the interrupt")
	waitUntil(t, "the echo", func() bool { return holds(chat(t, c, id), "assistant", "Echo: after the interrupt") != nil })
}
