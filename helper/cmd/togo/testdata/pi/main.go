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
	entry := func(role, text, reason string) {
		if enc == nil {
			f, err = os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			must(err)
			enc = json.NewEncoder(f)
			must(enc.Encode(map[string]any{"type": "session", "version": 3, "id": "private-pi", "timestamp": stamp(), "cwd": cwd}))
		}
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
	// Real Pi does not create a new session file until its first turn.
	if _, err := os.Stat(filepath.Join(cwd, "empty-chat")); os.IsNotExist(err) {
		entry("user", "desk", "")
		entry("assistant", "ready", "stop")
	}
	cmd := exec.Command("stty", "raw", "-echo")
	cmd.Stdin = os.Stdin
	must(cmd.Run())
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
