package daemon

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"strings"
)

// BinaryKind says how the program a service file names relates to the
// binary running now.
type BinaryKind int

const (
	// BinaryNoService means no service file is installed.
	BinaryNoService BinaryKind = iota
	// BinaryOK means the file names this binary.
	BinaryOK
	// BinaryMissing means the file names a program that is not there (or is
	// not executable). The manager accepts the start and cannot run it.
	BinaryMissing
	// BinaryOther means the file names another binary that exists.
	BinaryOther
	// BinaryUnknown means the file's program could not be read with
	// certainty (an ExecStart reset or a continuation line, or no program).
	// No finding is made.
	BinaryUnknown
)

// BinaryFinding is the result of reading a service file's program.
type BinaryFinding struct {
	Kind    BinaryKind
	Program string
}

// BinaryFinding reads the installed service file and compares the program it
// runs with s.Exe, the binary that is running now. It reads files only.
func (s Service) BinaryFinding() (BinaryFinding, error) {
	data, err := os.ReadFile(s.Path())
	if errors.Is(err, os.ErrNotExist) {
		return BinaryFinding{Kind: BinaryNoService}, nil
	}
	if err != nil {
		return BinaryFinding{}, fmt.Errorf("service file: %w", err)
	}
	var prog string
	if s.Manager == Systemd {
		prog = unitProgram(string(data))
	} else {
		prog = plistProgram(data)
	}
	if prog == "" {
		return BinaryFinding{Kind: BinaryUnknown}, nil
	}
	f := BinaryFinding{Program: prog}
	if !isExecutableFile(prog) {
		f.Kind = BinaryMissing
		return f, nil
	}
	if sameFile(prog, StableExecutable(s.Exe)) || sameFile(prog, s.Exe) || prog == s.Exe {
		f.Kind = BinaryOK
		return f, nil
	}
	f.Kind = BinaryOther
	return f, nil
}

func isExecutableFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// sameFile reports whether a and b are one file on disk. Comparing the files
// rather than the strings makes symlinks and paths that differ only in case
// (macOS volumes) equal.
func sameFile(a, b string) bool {
	ia, err := os.Stat(a)
	if err != nil {
		return false
	}
	ib, err := os.Stat(b)
	if err != nil {
		return false
	}
	return os.SameFile(ia, ib)
}

// plistProgram returns the first ProgramArguments string.
func plistProgram(data []byte) string {
	_, rest, ok := bytes.Cut(data, []byte("<key>ProgramArguments</key>"))
	if !ok {
		return ""
	}
	_, rest, ok = bytes.Cut(rest, []byte("<string>"))
	if !ok {
		return ""
	}
	val, _, ok := bytes.Cut(rest, []byte("</string>"))
	if !ok {
		return ""
	}
	var out bytes.Buffer
	dec := xml.NewDecoder(strings.NewReader("<s>" + string(val) + "</s>"))
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		if c, ok := tok.(xml.CharData); ok {
			out.Write(c)
		}
	}
	return out.String()
}

// unitProgram returns the program of the first ExecStart line, undoing the
// quoting systemdQuote applies.
func unitProgram(text string) string {
	// Any reset or continuation anywhere makes the effective command unclear.
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "ExecStart="); ok && (v == "" || strings.HasSuffix(line, `\`)) {
			return ""
		}
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		v, ok := strings.CutPrefix(line, "ExecStart=")
		if !ok {
			continue
		}
		if v == "" || strings.HasSuffix(line, `\`) {
			// A reset, or a value that continues on the next line: not read.
			return ""
		}
		v = strings.TrimLeft(v, "-@:+!")
		if !strings.HasPrefix(v, `"`) {
			f, _, _ := strings.Cut(v, " ")
			return f
		}
		var b strings.Builder
		for i := 1; i < len(v); i++ {
			switch c := v[i]; {
			case c == '\\' && i+1 < len(v):
				i++
				b.WriteByte(v[i])
			case (c == '%' || c == '$') && i+1 < len(v) && v[i+1] == c:
				i++
				b.WriteByte(c)
			case c == '"':
				return b.String()
			default:
				b.WriteByte(c)
			}
		}
		return b.String()
	}
	return ""
}
