package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/detect"
	"github.com/gettogo/togo/helper/internal/wire"
)

// recordings are the recorded screens with a prompt, by name.
func recordings(t *testing.T) map[string]string {
	t.Helper()
	files, _ := filepath.Glob("../detect/testdata/*/*.txt")
	out := map[string]string{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := detect.Detect(string(b)); ok {
			out[strings.TrimSuffix(strings.TrimPrefix(f, "../detect/testdata/"), ".txt")] = string(b)
		}
	}
	if len(out) < 100 {
		t.Fatalf("%d recordings", len(out))
	}
	return out
}

func listed(t *testing.T, st *Store) wire.Approval {
	t.Helper()
	res, err := st.list(t.Context(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(res)
	var out struct{ Approvals []wire.Approval }
	if err := json.Unmarshal(b, &out); err != nil || len(out.Approvals) != 1 {
		t.Fatalf("%v: %s", err, b)
	}
	return out.Approvals[0]
}

func sentTo(f *fakeTmux) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent
}

func approving(a wire.Approval) bool {
	for _, o := range a.Options {
		if o.Role != wire.RoleDeny {
			return true
		}
	}
	return a.AllowText
}

// Every recorded prompt that asks about a plan or a file change it does
// not say reaches a phone with nothing but its deny, and no answer that
// arrives all the same types a key: approve, any option, or words.
func TestWhatARequestDoesNotShowIsNotApprovedFromAPhone(t *testing.T) {
	probed := 0
	for name, screen := range recordings(t) {
		p, _ := detect.Detect(screen)
		if !p.Unshown {
			continue
		}
		probed++
		t.Run(name, func(t *testing.T) {
			path := keptPath(t)
			f, pub := &fakeTmux{screen: screen}, &fakePub{}
			st := kept(t, Config{Tmux: f, Pub: pub, Path: path})
			st.PromptSeen(t.Context(), "s_aaaaaaaaaa", p)
			probe := func(st *Store) {
				t.Helper()
				a := listed(t, st)
				if approving(a) || len(a.Options) == 0 {
					t.Fatalf("listed with %+v, text %v", a.Options, a.AllowText)
				}
				answers := []string{wire.DecisionApprove, "text:yes"}
				for _, o := range p.Options {
					if o.Role != wire.RoleDeny {
						answers = append(answers, fmt.Sprintf("option:%d", o.N))
					}
				}
				for _, d := range answers {
					if err := st.Answer(context.Background(), a.RequestID, d, wire.ByPhone); err == nil || len(sentTo(f)) != 0 {
						t.Fatalf("%s was taken: %v, keys %q", d, err, sentTo(f))
					}
				}
			}
			probe(st)
			for _, ev := range pub.snapshot() {
				if ev.kind != wire.EventApprovalOpen {
					continue
				}
				b, _ := json.Marshal(ev.payload)
				var open wire.ApprovalOpenEvent
				if err := json.Unmarshal(b, &open); err != nil || approving(open.Approval) {
					t.Fatalf("announced as %s", b)
				}
			}
			// The same after a restart, before and after the screen is
			// read again, and from a file that does not mark the request.
			st.Flush()
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range []string{string(b), strings.ReplaceAll(string(b), `"unshown":true`, `"unshown":false`)} {
				if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
					t.Fatal(err)
				}
				st = kept(t, Config{Tmux: f, Pub: &fakePub{}, Path: path})
				probe(st)
				st.Flush()
				probe(st)
			}
			// No is still answered from the phone.
			// The fake pane drops the dialog at the first key, which can be
			// an arrow.
			if err := st.Answer(t.Context(), listed(t, st).RequestID, wire.DecisionDeny, wire.ByPhone); len(sentTo(f)) == 0 {
				t.Fatalf("deny: %v, keys %q", err, sentTo(f))
			}
		})
	}
	if probed == 0 {
		t.Fatal("nothing probed")
	}
}

// Every other recorded prompt reaches a phone with all its choices.
func TestOtherPromptsKeepTheirChoices(t *testing.T) {
	for name, screen := range recordings(t) {
		p, _ := detect.Detect(screen)
		if p.Unshown {
			continue
		}
		st := New(Config{Tmux: &fakeTmux{screen: screen}, Pub: &fakePub{}})
		st.PromptSeen(t.Context(), "s_aaaaaaaaaa", p)
		if a, was := listed(t, st), st.Pending("")[0]; len(a.Options) != len(was.Options) || a.AllowText != was.AllowText || (a.Answerable == nil) != (was.Answerable == nil) {
			t.Errorf("%s: listed with %+v, had %+v", name, a.Options, was.Options)
		}
	}
}

// A change whose file the agent's hook names is answered as before.
func TestAFileNamedByItsHookIsStillAnswered(t *testing.T) {
	screen := recordings(t)["claude/edit-permission"]
	st := New(Config{Tmux: &fakeTmux{screen: screen}, Pub: &fakePub{}})
	p, _ := detect.Detect(screen)
	st.PromptSeen(t.Context(), "s_aaaaaaaaaa", p)
	st.OpenFromHook(t.Context(), "s_aaaaaaaaaa", wire.HookEvent{Agent: "claude", Data: wire.HookData{Tool: "Edit", Message: p.Title, Subject: p.Subject,
		Inspection: &wire.Inspection{Kind: wire.SubjectFile, Text: "src/config.ts", Source: wire.SourceHook}}})
	if a := listed(t, st); !approving(a) {
		t.Fatalf("listed with %+v", a.Options)
	}
}
