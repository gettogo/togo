// A local Pi terminal for daemon tests. It keeps the transcript open like
// a live writer and reads the real bracketed paste and Escape from tmux.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func screen(editor string) {
	rule := strings.Repeat("─", 40)
	fmt.Printf("\033[2J\033[H\033[?2004h%s\r\n%s\r\n%s\r\nproject\r\nmodel", rule, editor, rule)
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("0.73.1")
		return
	}
	// Pi takes --session <file> and --continue; anything else is not our
	// Pi and exits like the unknown-argument path of the real one.
	explicit, continueLast := "", false
	for i := 1; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--continue":
			continueLast = true
		case "--session":
			if i+1 >= len(os.Args) || explicit != "" {
				return
			}
			explicit, i = os.Args[i+1], i+1
		default:
			return
		}
	}
	cwd, err := os.Getwd()
	must(err)
	if f, err := os.OpenFile(filepath.Join(cwd, ".pi-argv"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		fmt.Fprintf(f, "%s %s\n", strings.Join(os.Args[1:], " "), cwd)
		f.Close()
	}
	path := filepath.Join(os.Getenv("HOME"), ".pi", "agent", "sessions", "-"+strings.ReplaceAll(cwd, "/", "-")+"--", "legacy.jsonl")
	if explicit != "" && explicit != "private-pi" {
		path = explicit
	}
	// "real" in .pi-test makes it write as the real Pi does: nothing before
	// the first prompt, a file and an id of its own, opened for each entry
	// and closed again, so no process holds it; the file the helper names
	// with --session when it does.
	modeEarly, _ := os.ReadFile(filepath.Join(cwd, ".pi-test"))
	realPi := strings.Contains(string(modeEarly), "real") && explicit != "private-pi"
	id := "private-pi"
	if realPi {
		id = fmt.Sprintf("pi-%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	if realPi && explicit == "" {
		path = filepath.Join(filepath.Dir(path), time.Now().UTC().Format("2006-01-02T15-04-05-000Z")+"_"+id+".jsonl")
	}
	must(os.MkdirAll(filepath.Dir(path), 0700))
	stamp := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }
	var enc *json.Encoder
	opened := false
	put := func(v any) {
		if !realPi {
			must(enc.Encode(v))
			return
		}
		w, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		must(err)
		must(json.NewEncoder(w).Encode(v))
		must(w.Close())
	}
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	seq := 0
	openTranscript := func() {
		if realPi && !opened {
			opened = true
			put(map[string]any{"type": "session", "version": 3, "id": id, "timestamp": stamp(), "cwd": cwd})
		}
		if enc == nil && !realPi {
			f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			must(err)
			enc = json.NewEncoder(f)
			must(enc.Encode(map[string]any{"type": "session", "version": 3, "id": id, "timestamp": stamp(), "cwd": cwd}))
		}
	}
	entry := func(role, text, reason string) {
		openTranscript()
		seq++
		var parent any
		if seq > 1 {
			parent = fmt.Sprint(seq - 1)
		}
		msg := map[string]any{"role": role, "timestamp": time.Now().UnixMilli(), "content": []map[string]string{{"type": "text", "text": text}}}
		if role == "assistant" {
			msg["stopReason"] = reason
			msg["model"] = "test"
			msg["provider"] = "local"
		}
		put(map[string]any{"type": "message", "id": fmt.Sprint(seq), "parentId": parent, "timestamp": stamp(), "message": msg})
	}
	// A .pi-test file in the folder sets what a test needs: "quiet" starts
	// with no prompt at all, "fill=N" first writes about N bytes of past
	// turns, "ask" shows a question on the screen and waits there,
	// "holdpaste" logs a paste but never shows the input line as taken,
	// and "holdrecord" clears the line on Enter yet writes the user record
	// only after the test releases it; with "movedon" the release instead
	// carries the desk on with a different question and its answer, so the
	// held text never joins the record. Every paste and every Enter is
	// appended to .pi-events beside .pi-test as "paste <hash>" or
	// "enter <hash>", the hash the first 12 hex of the text's sha256:
	// tests count those lines to see how often a prompt really reached the
	// terminal. Every other key is logged too: "escape <hash>" for every
	// Escape, read before what follows it, then "stop <hash>" for one that
	// ends a turn, "clear <hash>" for Ctrl-U and "key <hash>" for a typed
	// character, so a test can tell that no key at all arrived. A
	// test releases a hold by touching a file beside .pi-test:
	// .pi-turn ends a turn held open by "hold", .pi-paste lets a held
	// paste draw its taken input line, and .pi-record lets the held user
	// record be written.
	mode, _ := os.ReadFile(".pi-test")
	eventsPath := filepath.Join(cwd, ".pi-events")
	logEvent := func(kind, text string) {
		sum := sha256.Sum256([]byte(text))
		f, err := os.OpenFile(eventsPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return
		}
		defer f.Close()
		fmt.Fprintf(f, "%s %x\n", kind, sum[:6])
	}
	holdPaste := strings.Contains(string(mode), "holdpaste")
	holdRecord := strings.Contains(string(mode), "holdrecord")
	movedOn := strings.Contains(string(mode), "movedon")
	released := func(name string) bool { _, err := os.Stat(filepath.Join(cwd, name)); return err == nil }
	// A resumed desk continues the file: message IDs and parent IDs follow
	// the last entry, and the file keeps its one header.
	resumeFrom := func(from string) {
		data, err := os.ReadFile(from)
		must(err)
		seq = strings.Count(string(data), "\n") - 1
		f, err = os.OpenFile(from, os.O_WRONLY|os.O_APPEND, 0600)
		must(err)
		enc = json.NewEncoder(f)
		// A process killed mid-turn leaves its last user record with no
		// answer. A resumed desk is interrupted, not still running: the
		// stand-in closes the turn with the same record a stop writes.
		var last struct {
			Type    string `json:"type"`
			Message struct {
				Role string `json:"role"`
			} `json:"message"`
		}
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			if err := json.Unmarshal([]byte(line), &last); err != nil {
				panic(err)
			}
		}
		if last.Type == "message" && last.Message.Role == "user" {
			entry("assistant", "stopped", "aborted")
		}
	}
	// A fresh Pi has no transcript, even a header, until its first turn.
	// --session with a file that exists continues it, as the real Pi does.
	_, statErr := os.Stat(path)
	if continueLast || explicit == "private-pi" || explicit != "" && statErr == nil {
		opened = true
		from := explicit
		if from == "" || from == "private-pi" {
			// The resume by id names this folder's one file; a bare
			// --continue takes the newest one.
			paths, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".pi/agent/sessions/*/*.jsonl"))
			must(err)
			sort.Strings(paths)
			if from == "" {
				if len(paths) == 0 {
					panic("continue needs a transcript")
				}
				from = paths[len(paths)-1]
			} else {
				if len(paths) != 1 {
					panic("resume needs one transcript")
				}
				from = paths[0]
			}
		}
		resumeFrom(from)
	} else if _, err := os.Stat(filepath.Join(cwd, "empty-chat")); os.IsNotExist(err) && !realPi {
		openTranscript()
		var fill int
		for _, word := range strings.Fields(string(mode)) {
			if n, ok := strings.CutPrefix(word, "fill="); ok {
				fmt.Sscan(n, &fill)
			}
		}
		for {
			st, err := f.Stat()
			must(err)
			if st.Size() >= int64(fill) {
				break
			}
			entry("user", fmt.Sprint("earlier question ", seq), "")
			entry("assistant", strings.Repeat("an earlier answer ", 60), "stop")
		}
		if !strings.Contains(string(mode), "quiet") {
			entry("user", "desk", "")
			entry("assistant", "ready", "stop")
		}
	}
	cmd := exec.Command("stty", "raw", "-echo")
	cmd.Stdin = os.Stdin
	must(cmd.Run())
	if strings.Contains(string(mode), "ask") {
		fmt.Print("\033[2J\033[H$ ./deploy.sh staging\r\nBuilding release bundle... done\r\nUploading 14 files to staging\r\nOverwrite existing release v2.3.1? [y/n]")
		for {
			time.Sleep(time.Hour)
		}
	}
	screen("")
	in := bufio.NewReader(os.Stdin)
	var pending string
	var pasteID int
	waiting := false
	// A held turn ends either under Escape or when the test touches
	// .pi-turn; whoever gets there first writes the closing record. A
	// turn ended by a key logs that key first, under the same lock, so the
	// log already holds it when the record shows the turn ended.
	var turnMu sync.Mutex
	finishTurn := func(text, reason, key string) bool {
		turnMu.Lock()
		defer turnMu.Unlock()
		if !waiting {
			return false
		}
		waiting = false
		if key != "" {
			logEvent(key, "")
		}
		entry("assistant", text, reason)
		screen("")
		return true
	}
	for {
		ch, err := in.ReadByte()
		if err != nil {
			return
		}
		switch ch {
		case 21: // Ctrl-U clears a draft at the desk.
			logEvent("clear", pending)
			pending = ""
			screen("")
		default:
			if ch >= 32 && ch < 127 {
				logEvent("key", string(ch))
				pending += string(ch)
				screen(pending)
			}
		case 27:
			// Every Escape is logged before anything reads on, so one that
			// meets no running turn and starts no paste still shows.
			logEvent("escape", "")
			if finishTurn("stopped", "aborted", "stop") {
				continue
			}
			start := make([]byte, 5)
			for i := range start {
				start[i], err = in.ReadByte()
				must(err)
			}
			if string(start) != "[200~" {
				panic("expected bracketed paste")
			}
			data, err := in.ReadString(27)
			must(err)
			for _, b := range []byte("[201~") {
				c, err := in.ReadByte()
				must(err)
				if c != b {
					panic("paste end")
				}
			}
			pending = strings.ReplaceAll(strings.TrimSuffix(data, "\033"), "\r", "\n")
			pending = strings.ReplaceAll(pending, "\t", "    ")
			logEvent("paste", pending)
			if holdPaste {
				// The paste is in and logged, but the input line never
				// shows it taken, so the typist waits before Enter.
				for !released(".pi-paste") {
					time.Sleep(50 * time.Millisecond)
				}
			}
			// Pi draws the whole draft or a numbered badge. Keep the
			// original text for the record when Enter arrives.
			shown := strings.ReplaceAll(pending, "\n", "\r\n")
			lines := 1 + strings.Count(pending, "\n")
			units := len(utf16.Encode([]rune(pending)))
			if lines > 10 || units > 1000 {
				pasteID++
				if lines > 10 {
					shown = fmt.Sprintf("[paste #%d +%d lines]", pasteID, lines)
				} else {
					shown = fmt.Sprintf("[paste #%d %d chars]", pasteID, units)
				}
			}
			screen(shown)
		case '\r':
			logEvent("enter", pending)
			// Like the live editor, write the trimmed text to the transcript.
			held := strings.TrimSpace(pending)
			pending = ""
			screen("")
			if holdRecord {
				// Enter landed and the input line shows it clear, yet
				// the user record only joins the transcript when the
				// test releases it.
				for !released(".pi-record") {
					time.Sleep(50 * time.Millisecond)
				}
				if movedOn {
					// The person moved on while the prompt's turn
					// never opened: the desk takes a new question and
					// answers it, and the held text never joins the
					// transcript.
					entry("user", "moved on without it", "")
					entry("assistant", "answering the new question", "stop")
					continue
				}
			}
			entry("user", held, "")
			turnMu.Lock()
			waiting = held == "hold"
			onHold := waiting
			turnMu.Unlock()
			if onHold {
				// stdin sits blocked while the turn is held, so
				// .pi-turn is watched here, apart from ReadByte.
				go func() {
					for {
						time.Sleep(50 * time.Millisecond)
						if released(".pi-turn") {
							finishTurn("ok", "stop", "")
							return
						}
						turnMu.Lock()
						still := waiting
						turnMu.Unlock()
						if !still {
							return
						}
					}
				}()
			} else {
				entry("assistant", "ok", "stop")
			}
		}
	}
}
