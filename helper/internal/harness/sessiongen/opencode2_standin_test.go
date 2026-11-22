package sessiongen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// journalEvents reads the 2.x journal: one event per line.
func journalEvents(t *testing.T, home string) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(OpenCodeJournal(home))
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("journal line %q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

func eventsOf(evs []map[string]any, typ string) []map[string]any {
	var out []map[string]any
	for _, e := range evs {
		if e["type"] == typ {
			out = append(out, e)
		}
	}
	return out
}

func dataOf(e map[string]any) map[string]any { d, _ := e["data"].(map[string]any); return d }

func standinScript(home string) Script {
	return Script{Seed: 7, Start: time.Date(2026, 11, 22, 1, 0, 0, 0, time.UTC), Gap: time.Millisecond,
		Cwd: filepath.Join(home, "w"), OutsideHome: true}
}

// A turn can carry the text of its reply, which the generated prose
// replaces.
func TestOpenCode2TurnWritesTheGivenReply(t *testing.T) {
	home := t.TempDir()
	l, err := Write(home, &OpenCode2{}, standinScript(home))
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Append(Turn{Prompt: "hello", Reply: "Echo: hello"}); err != nil {
		t.Fatal(err)
	}
	texts := eventsOf(journalEvents(t, home), "session.text.ended")
	if len(texts) != 1 || dataOf(texts[0])["text"] != "Echo: hello" {
		t.Fatalf("text.ended events = %v", texts)
	}
}

// A permission names the prompt's own command and the prompt's own text,
// and the turn ends with the given reply after the answer.
func TestOpenCode2AskWithPermission(t *testing.T) {
	home := t.TempDir()
	p := &OpenCode2{}
	l, err := Write(home, p, standinScript(home))
	if err != nil {
		t.Fatal(err)
	}
	id, err := p.AskWith(l, AskSpec{Kind: AskPermission, Prompt: "RUN: ls", Command: "ls"})
	if err != nil {
		t.Fatal(err)
	}
	evs := journalEvents(t, home)
	asked := eventsOf(evs, "permission.asked")
	if len(asked) != 1 || dataOf(asked[0])["id"] != id {
		t.Fatalf("permission.asked = %v, id %q", asked, id)
	}
	if res, _ := dataOf(asked[0])["resources"].([]any); len(res) != 1 || res[0] != "ls" {
		t.Errorf("resources = %v, want [ls]", res)
	}
	inbox := eventsOf(evs, "session.inbox.enqueued")
	if len(inbox) != 1 {
		t.Fatalf("inbox = %v", inbox)
	}
	payload := dataOf(inbox[0])["item"].(map[string]any)["payload"].(map[string]any)
	if payload["text"] != "RUN: ls" {
		t.Errorf("prompt text = %v", payload["text"])
	}
	if err := p.EndAskReply(l, "Answered: once"); err != nil {
		t.Fatal(err)
	}
	texts := eventsOf(journalEvents(t, home), "session.text.ended")
	if len(texts) != 1 || dataOf(texts[0])["text"] != "Answered: once" {
		t.Errorf("text.ended = %v", texts)
	}
}

// A question carries the prompt's text and the options it was given.
func TestOpenCode2AskWithQuestion(t *testing.T) {
	home := t.TempDir()
	p := &OpenCode2{}
	l, err := Write(home, p, standinScript(home))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.AskWith(l, AskSpec{Kind: AskQuestion, Prompt: "ASK Which color?", Question: "Which color?", Options: []string{"Red", "Blue", "Green"}}); err != nil {
		t.Fatal(err)
	}
	forms := eventsOf(journalEvents(t, home), "form.created")
	if len(forms) != 1 {
		t.Fatalf("form.created = %v", forms)
	}
	f := dataOf(forms[0])["form"].(map[string]any)
	field := f["fields"].([]any)[0].(map[string]any)
	if field["description"] != "Which color?" {
		t.Errorf("description = %v", field["description"])
	}
	opts := field["options"].([]any)
	var got []string
	for _, o := range opts {
		got = append(got, o.(map[string]any)["value"].(string))
	}
	if strings.Join(got, ",") != "Red,Blue,Green" {
		t.Errorf("options = %v", got)
	}
}

// A held turn ends with the given reply.
func TestOpenCode2FinishReply(t *testing.T) {
	home := t.TempDir()
	p := &OpenCode2{}
	l, err := Write(home, p, standinScript(home))
	if err != nil {
		t.Fatal(err)
	}
	msg, err := p.Hold(l, "SLOW 1")
	if err != nil {
		t.Fatal(err)
	}
	if err := p.FinishReply(l, msg, "Echo: SLOW 1"); err != nil {
		t.Fatal(err)
	}
	texts := eventsOf(journalEvents(t, home), "session.text.ended")
	if len(texts) != 1 || dataOf(texts[0])["text"] != "Echo: SLOW 1" {
		t.Errorf("text.ended = %v", texts)
	}
}

// A profile that resumes a session writes no creation: its turns go to the
// session the journal already holds.
func TestOpenCode2ResumeWritesNoSession(t *testing.T) {
	home := t.TempDir()
	first := &OpenCode2{}
	l, err := Write(home, first, standinScript(home))
	if err != nil {
		t.Fatal(err)
	}
	_ = l
	second := &OpenCode2{Resume: first.Session()}
	l2, err := Write(home, second, standinScript(home))
	if err != nil {
		t.Fatal(err)
	}
	if err := l2.Append(Turn{Prompt: "again", Reply: "ok"}); err != nil {
		t.Fatal(err)
	}
	evs := journalEvents(t, home)
	if n := len(eventsOf(evs, "session.created")); n != 1 {
		t.Errorf("%d sessions created, want 1", n)
	}
	inbox := eventsOf(evs, "session.inbox.enqueued")
	if len(inbox) != 1 || dataOf(inbox[0])["sessionID"] != first.Session() {
		t.Errorf("the prompt went to %v, want %s", inbox, first.Session())
	}
}
