// A local Pi terminal for daemon tests. It keeps the transcript open like
// a live writer and reads the real bracketed paste and Escape from tmux.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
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
	if len(os.Args) != 1 && (len(os.Args) != 3 || os.Args[1] != "--session") {
		return
	}
	cwd, err := os.Getwd()
	must(err)
	path := filepath.Join(os.Getenv("HOME"), ".pi", "agent", "sessions", "-"+strings.ReplaceAll(cwd, "/", "-")+"--", "legacy.jsonl")
	if len(os.Args) == 3 {
		path = os.Args[2]
		if path == "private-pi" {
			paths, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".pi/agent/sessions/*/*.jsonl"))
			must(err)
			if len(paths) != 1 {
				panic("resume needs one transcript")
			}
			path = paths[0]
		}
	}
	must(os.MkdirAll(filepath.Dir(path), 0700))
	stamp := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }
	var enc *json.Encoder
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	seq := 0
	openTranscript := func() {
		if enc == nil {
			f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			must(err)
			enc = json.NewEncoder(f)
			must(enc.Encode(map[string]any{"type": "session", "version": 3, "id": "private-pi", "timestamp": stamp(), "cwd": cwd}))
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
		must(enc.Encode(map[string]any{"type": "message", "id": fmt.Sprint(seq), "parentId": parent, "timestamp": stamp(), "message": msg}))
	}
	// A .pi-test file in the folder sets what a test needs: "quiet" starts
	// with no prompt at all, "fill=N" first writes about N bytes of past
	// turns, and "ask" shows a question on the screen and waits there.
	mode, _ := os.ReadFile(".pi-test")
	// A fresh Pi has no transcript, even a header, until its first turn.
	if len(os.Args) == 3 && os.Args[2] == "private-pi" {
		// Resume the existing file. Message IDs and parent IDs continue
		// after the last entry, exactly one header at the beginning.
		data, err := os.ReadFile(path)
		must(err)
		seq = strings.Count(string(data), "\n") - 1
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
		must(err)
		enc = json.NewEncoder(f)
	} else if _, err := os.Stat(filepath.Join(cwd, "empty-chat")); os.IsNotExist(err) {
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
	waiting := false
	for {
		ch, err := in.ReadByte()
		if err != nil {
			return
		}
		switch ch {
		case 21: // Ctrl-U clears a draft at the desk.
			pending = ""
			screen("")
		default:
			if ch >= 32 && ch < 127 {
				pending += string(ch)
				screen(pending)
			}
		case 27:
			if waiting {
				waiting = false
				entry("assistant", "stopped", "aborted")
				screen("")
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
			screen("paste")
		case '\r':
			entry("user", pending, "")
			waiting = pending == "hold"
			if !waiting {
				entry("assistant", "ok", "stop")
			}
			pending = ""
			screen("")
		}
	}
}
