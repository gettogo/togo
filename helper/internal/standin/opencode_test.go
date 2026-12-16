package standin

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/gettogo/togo/helper/internal/harness/adapters/opencode"
	"github.com/gettogo/togo/helper/internal/harness/sessiongen"
	"github.com/gettogo/togo/helper/internal/harness/spec"
	"github.com/gettogo/togo/helper/internal/standin/answers"
)

// The version is what opencode2.yaml reads, in the range it takes, and the
// footer the terminal draws is the row the adapter waits for before it types.
func TestOpenCodeSatisfiesTheAdapter(t *testing.T) {
	a, err := spec.Parse(opencode.AdapterFile2())
	if err != nil {
		t.Fatalf("adapter: %v", err)
	}
	code, out, _ := run("/x/opencode", "--version")
	if code != 0 || out != OpenCodeVersion+"\n" {
		t.Fatalf("--version = %d %q", code, out)
	}
	if got := strings.Join(a.Harness.Version, " "); got != "opencode --version" {
		t.Fatalf("the adapter asks %q", got)
	}
	if re := compile(t, a.Harness.Pattern); re == nil || re.FindStringSubmatch(out) == nil {
		t.Fatalf("the adapter's pattern %q does not read %q", a.Harness.Pattern, out)
	}
	if !strings.HasPrefix(OpenCodeVersion, "2.") {
		t.Errorf("version %s is outside %s", OpenCodeVersion, a.Harness.Range)
	}
	ready := regexp.MustCompile(a.Ready)
	rows := OpenCodeFooter(100, "stand-in standin", "/w", "", false)
	if !ready.MatchString(rows[1]) {
		t.Errorf("the adapter's ready row %q does not match %q", a.Ready, rows[1])
	}
	if len(a.Modes.Screen) == 0 || !regexp.MustCompile(a.Modes.Screen[0].Line).MatchString(rows[1]) {
		t.Errorf("the adapter's mode row does not match %q", rows[1])
	}
	if code, _, errOut := run("opencode", "models"); code == 0 || errOut == "" {
		t.Errorf("an unimplemented subcommand: exit %d stderr %q", code, errOut)
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// `opencode serve` answers the health check the engine waits for with Basic
// auth (user opencode, the password of OPENCODE_PASSWORD) and refuses
// anything else.
func TestOpenCodeServeChecksThePassword(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENCODE_PASSWORD", "s3cret")
	port := freePort(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan int)
	go func() {
		done <- runOpenCodeServe(ctx, []string{"--hostname", "127.0.0.1", "--port", strconv.Itoa(port)}, io.Discard)
	}()
	get := func(user, pw string) int {
		req, _ := http.NewRequest("GET", "http://127.0.0.1:"+strconv.Itoa(port)+"/api/info", nil)
		if user != "" {
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user+":"+pw)))
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0
		}
		res.Body.Close()
		return res.StatusCode
	}
	waitFor(t, "the server", func() bool { return get("opencode", "s3cret") != 0 })
	if got := get("opencode", "s3cret"); got != 200 {
		t.Errorf("/api/info = %d, want 200", got)
	}
	if got := get("opencode", "wrong"); got != 401 {
		t.Errorf("wrong password = %d, want 401", got)
	}
	if got := get("", ""); got != 401 {
		t.Errorf("no credentials = %d, want 401", got)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit %d", code)
	}
}

func TestOpenCodeServeNeedsItsArguments(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OPENCODE_PASSWORD", "")
	if code := runOpenCodeServe(t.Context(), []string{"--port", "1"}, io.Discard); code == 0 {
		t.Error("it started without a password")
	}
}

func startOpenCode(t *testing.T) (a *OpenCode, keys io.Writer, screen *lockedBuffer) {
	t.Helper()
	home := t.TempDir()
	cwd := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	in, w := io.Pipe()
	screen = &lockedBuffer{}
	a = &OpenCode{Home: home, Cwd: cwd, TogoSession: "s_test", In: in, Out: screen, Size: func() (int, int) { return 24, 100 }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		w.Close()
		<-done
	})
	return a, w, screen
}

func journal(t *testing.T, a *OpenCode) string {
	t.Helper()
	b, _ := os.ReadFile(sessiongen.OpenCodeJournal(a.Home))
	return string(b)
}

// dataField is data.key of the first event of type typ in the journal.
func dataField(t *testing.T, a *OpenCode, typ, key string) string {
	t.Helper()
	for _, l := range strings.Split(journal(t, a), "\n") {
		var ev struct {
			Type string         `json:"type"`
			Data map[string]any `json:"data"`
		}
		if json.Unmarshal([]byte(l), &ev) == nil && ev.Type == typ {
			if v, ok := ev.Data[key].(string); ok {
				return v
			}
			if f, ok := ev.Data["form"].(map[string]any); ok {
				v, _ := f[key].(string)
				return v
			}
		}
	}
	t.Fatalf("no %s with %s in %s", typ, key, journal(t, a))
	return ""
}

func TestOpenCodeEchoesAPrompt(t *testing.T) {
	a, keys, screen := startOpenCode(t)
	waitFor(t, "the footer", func() bool { return strings.Contains(screen.String(), "Build · stand-in") })
	if journal(t, a) != "" {
		t.Fatal("the journal has events before the first prompt")
	}
	io.WriteString(keys, "\x1b[200~hello there\x1b[201~")
	waitFor(t, "the typed text", func() bool { return strings.Contains(screen.String(), "┃  hello there") })
	io.WriteString(keys, "\r")
	waitFor(t, "the echo in the journal", func() bool {
		j := journal(t, a)
		return strings.Contains(j, `"text":"hello there"`) && strings.Contains(j, `"text":"Echo: hello there"`) &&
			strings.Contains(j, "session.execution.succeeded")
	})
	waitFor(t, "the reply on screen", func() bool { return strings.Contains(screen.String(), "Echo: hello there") })
}

// RUN: raises a permission for the command and waits; the answer the server
// writes to the journal (the helper answered) ends the turn with a reply that
// names it, and the answer is recorded for a test to read.
func TestOpenCodeRunAsksForPermission(t *testing.T) {
	for _, tc := range []struct{ reply, decision string }{{"once", "allow"}, {"always", "allow"}, {"reject", "deny"}} {
		t.Run(tc.reply, func(t *testing.T) {
			a, keys, screen := startOpenCode(t)
			io.WriteString(keys, "RUN: ls\r")
			waitFor(t, "the permission", func() bool { return strings.Contains(journal(t, a), "permission.asked") })
			j := journal(t, a)
			if !strings.Contains(j, `"resources":["ls"]`) {
				t.Errorf("the permission does not name the command: %s", j)
			}
			if strings.Contains(j, "Answered") {
				t.Fatal("the turn went on before the answer")
			}
			per, sess := dataField(t, a, "permission.asked", "id"), dataField(t, a, "permission.asked", "sessionID")
			// The server's write, as reply2 makes it.
			f, err := os.OpenFile(sessiongen.OpenCodeJournal(a.Home), os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			io.WriteString(f, `{"id":"evt_reply","created":1,"type":"permission.replied","data":{"sessionID":"`+sess+`","requestID":"`+per+`","reply":"`+tc.reply+`"}}`+"\n")
			f.Close()
			waitFor(t, "the reply", func() bool { return strings.Contains(journal(t, a), `"text":"Answered: `+tc.reply+`"`) })
			waitFor(t, "the reply on screen", func() bool { return strings.Contains(screen.String(), "Answered: "+tc.reply) })
			got, err := answers.Read(a.Home, "s_test")
			if err != nil || len(got) != 1 || got[0].Kind != "permission" || got[0].Answer != tc.reply || got[0].Decision != tc.decision || got[0].Prompt != "ls" {
				t.Errorf("answers = %+v, %v", got, err)
			}
		})
	}
}

func TestOpenCodeAskRaisesAQuestionWithOptions(t *testing.T) {
	a, keys, _ := startOpenCode(t)
	io.WriteString(keys, "ASK Which color?\r")
	waitFor(t, "the form", func() bool { return strings.Contains(journal(t, a), "form.created") })
	j := journal(t, a)
	for _, want := range []string{`"description":"Which color?"`, `"value":"Red"`, `"value":"Blue"`} {
		if !strings.Contains(j, want) {
			t.Errorf("the form lacks %s: %s", want, j)
		}
	}
	frm, sess := dataField(t, a, "form.created", "id"), dataField(t, a, "form.created", "sessionID")
	f, _ := os.OpenFile(sessiongen.OpenCodeJournal(a.Home), os.O_APPEND|os.O_WRONLY, 0o644)
	io.WriteString(f, `{"id":"evt_reply","created":1,"type":"form.replied","data":{"id":"`+frm+`","sessionID":"`+sess+`","answer":{"q0":"Blue"}}}`+"\n")
	f.Close()
	waitFor(t, "the reply", func() bool { return strings.Contains(journal(t, a), `"text":"Answered: Blue"`) })
	got, _ := answers.Read(a.Home, "s_test")
	if len(got) != 1 || got[0].Kind != "question" || got[0].Answer != "Blue" || got[0].Decision != "" {
		t.Errorf("answers = %+v", got)
	}
}

// An interrupt ends the turn that waits, and the next prompt is taken.
func TestOpenCodeInterruptEndsAWaitingTurn(t *testing.T) {
	a, keys, _ := startOpenCode(t)
	io.WriteString(keys, "RUN: ls\r")
	waitFor(t, "the permission", func() bool { return strings.Contains(journal(t, a), "permission.asked") })
	sess := dataField(t, a, "permission.asked", "sessionID")
	f, _ := os.OpenFile(sessiongen.OpenCodeJournal(a.Home), os.O_APPEND|os.O_WRONLY, 0o644)
	io.WriteString(f, `{"id":"evt_int","created":1,"type":"session.execution.interrupted","data":{"sessionID":"`+sess+`"}}`+"\n")
	f.Close()
	waitFor(t, "the terminal to take the next prompt", func() bool {
		io.WriteString(keys, "again\r")
		return strings.Contains(journal(t, a), `"text":"Echo: again"`)
	})
	if got, _ := answers.Read(a.Home, "s_test"); len(got) != 0 {
		t.Errorf("an interrupted request was recorded as answered: %+v", got)
	}
}

func TestOpenCodeSlowPromptWorksThenAnswers(t *testing.T) {
	a, keys, screen := startOpenCode(t)
	io.WriteString(keys, "SLOW 2\r")
	waitFor(t, "the working marker", func() bool { return strings.Contains(screen.String(), "Working") })
	waitFor(t, "the prompt in the journal", func() bool { return strings.Contains(journal(t, a), `"text":"SLOW 2"`) })
	if strings.Contains(journal(t, a), "Echo: SLOW 2") {
		t.Error("the reply was written before the delay ended")
	}
	waitFor(t, "the reply", func() bool { return strings.Contains(journal(t, a), `"text":"Echo: SLOW 2"`) })
}

func TestOpenCodePrintWritesNumberedLines(t *testing.T) {
	_, keys, screen := startOpenCode(t)
	io.WriteString(keys, "PRINT 30\r")
	waitFor(t, "the last line and the reply", func() bool {
		s := screen.String()
		return strings.Contains(s, "line 30") && strings.Contains(s, "Printed 30 lines")
	})
}

// A terminal started with --session continues that conversation.
func TestOpenCodeResumesASession(t *testing.T) {
	a, keys, _ := startOpenCode(t)
	io.WriteString(keys, "first\r")
	waitFor(t, "the first reply", func() bool { return strings.Contains(journal(t, a), "Echo: first") })
	sess := dataField(t, a, "session.created", "sessionID")

	in, w := io.Pipe()
	screen := &lockedBuffer{}
	b := &OpenCode{Home: a.Home, Cwd: a.Cwd, Session: sess, TogoSession: "s_test", In: in, Out: screen, Size: func() (int, int) { return 24, 100 }}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { b.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); w.Close(); <-done })
	io.WriteString(w, "second\r")
	waitFor(t, "the second reply", func() bool { return strings.Contains(journal(t, a), "Echo: second") })
	if n := strings.Count(journal(t, a), "session.created"); n != 1 {
		t.Errorf("%d sessions created, want 1", n)
	}
}

func TestOpenCodeHomeBecomesAChat(t *testing.T) {
	draw := openCodeComposer(true)
	rows := draw(100, "Stub Local", "/w", "", false)
	if len(rows) != 5 || !strings.HasPrefix(rows[1], "┃  Ask anything…") || rows[0] != "┃" || rows[2] != "┃" || !strings.HasPrefix(rows[4], "╹▀") {
		t.Fatal("missing home composer")
	}
	if input := draw(100, "Stub Local", "/w", "one\ntwo", false)[1]; input != "┃  one two" {
		t.Fatal(input)
	}
	draw(100, "Stub Local", "/w", "", true)
	if draw(100, "Stub Local", "/w", "", false)[1] != "┃" || openCodeComposer(false)(100, "Stub Local", "/w", "", false)[1] != "┃" {
		t.Fatal("a named conversation still shows the home screen")
	}
}
