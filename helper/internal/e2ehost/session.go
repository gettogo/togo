package e2ehost

import (
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/sys/unix"
)

// envAllowed reports whether an SSH env request may set name.
func envAllowed(name string) bool {
	return name == "TERM" || name == "LANG" || strings.HasPrefix(name, "LC_")
}

type ptyRequest struct {
	Term               string
	Cols, Rows, PW, PH uint32
	Modes              string
}

type windowChange struct{ Cols, Rows, PW, PH uint32 }

// lockedWriter serializes writes from the goroutines that copy a command's
// stdout and stderr into one channel.
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// session handles the requests of one session channel: env, pty-req,
// window-change, then exec or shell. Anything else is refused.
func (s *SSHServer) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	var (
		extra []string
		pty   *ptyRequest
		proc  *process
	)
	defer func() {
		if proc != nil {
			proc.kill()
			<-proc.done
		}
	}()
	reply := func(r *ssh.Request, ok bool) {
		if r.WantReply {
			r.Reply(ok, nil)
		}
	}
	for r := range reqs {
		switch r.Type {
		case "env":
			var e struct{ Name, Value string }
			if ssh.Unmarshal(r.Payload, &e) != nil || !envAllowed(e.Name) || proc != nil {
				reply(r, false)
				continue
			}
			extra = append(extra, e.Name+"="+e.Value)
			reply(r, true)
		case "pty-req":
			var p ptyRequest
			if ssh.Unmarshal(r.Payload, &p) != nil || proc != nil {
				reply(r, false)
				continue
			}
			pty = &p
			reply(r, true)
		case "window-change":
			var w windowChange
			if ssh.Unmarshal(r.Payload, &w) != nil {
				reply(r, false)
				continue
			}
			if proc != nil {
				proc.resize(w)
			} else if pty != nil {
				pty.Cols, pty.Rows = w.Cols, w.Rows
			}
			reply(r, pty != nil)
		case "exec", "shell":
			if proc != nil {
				reply(r, false)
				continue
			}
			args := []string{"-i"}
			if r.Type == "exec" {
				var e struct{ Command string }
				if ssh.Unmarshal(r.Payload, &e) != nil {
					reply(r, false)
					continue
				}
				args = []string{"-c", e.Command}
			}
			p, err := s.start(ch, extra, pty, args)
			if err != nil {
				reply(r, false)
				continue
			}
			proc = p
			reply(r, true)
		default:
			reply(r, false)
		}
	}
}

// process is a running command of a session.
type process struct {
	cmd      *exec.Cmd
	masterFD int      // pty master, or -1
	closers  []func() // release the parent's ends of the command's I/O
	done     chan struct{}
	once     sync.Once
}

func (p *process) resize(w windowChange) {
	if p.masterFD >= 0 {
		unix.IoctlSetWinsize(p.masterFD, unix.TIOCSWINSZ, &unix.Winsize{Row: uint16(w.Rows), Col: uint16(w.Cols)})
	}
}

// kill hangs up the command's process group and, if it survives, kills it.
// The parent's ends of the I/O are closed too, as a closing sshd does: a
// command that is exiting can block flushing its tty to a master nobody reads.
func (p *process) kill() {
	p.once.Do(func() {
		pid := p.cmd.Process.Pid
		_ = syscall.Kill(-pid, syscall.SIGHUP)
		for _, c := range p.closers {
			c()
		}
		go func() {
			select {
			case <-p.done:
			case <-time.After(2 * time.Second):
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			}
		}()
	})
}

// start runs /bin/sh with args for ch, on a pty when one was requested, and
// reports the exit status on the channel when it ends.
func (s *SSHServer) start(ch ssh.Channel, extra []string, pty *ptyRequest, args []string) (*process, error) {
	if pty != nil && pty.Term != "" {
		extra = append(extra, "TERM="+pty.Term)
	}
	cmd, err := s.run.CommandWithEnv(context.Background(), extra, "/bin/sh", args...)
	if err != nil {
		return nil, err
	}
	p := &process{cmd: cmd, masterFD: -1, done: make(chan struct{})}
	var copiers sync.WaitGroup
	var closers []func()
	out := lockedWriter{mu: &sync.Mutex{}, w: ch}

	if pty != nil {
		master, slave, fd, err := openPTY()
		if err != nil {
			return nil, err
		}
		p.masterFD = fd
		p.resize(windowChange{Cols: pty.Cols, Rows: pty.Rows})
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
		if err := cmd.Start(); err != nil {
			slave.Close()
			master.Close()
			return nil, err
		}
		slave.Close()
		closers = append(closers, func() { master.Close() })
		copiers.Add(1)
		go func() { defer copiers.Done(); io.Copy(out, master) }()
		go func() { io.Copy(master, ch) }()
	} else {
		inR, inW, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		outR, outW, err := os.Pipe()
		if err != nil {
			inR.Close()
			inW.Close()
			return nil, err
		}
		errR, errW, err := os.Pipe()
		if err != nil {
			inR.Close()
			inW.Close()
			outR.Close()
			outW.Close()
			return nil, err
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		err = cmd.Start()
		inR.Close()
		outW.Close()
		errW.Close()
		if err != nil {
			inW.Close()
			outR.Close()
			errR.Close()
			return nil, err
		}
		closers = append(closers, func() { outR.Close(); errR.Close(); inW.Close() })
		copiers.Add(2)
		go func() { defer copiers.Done(); io.Copy(out, outR) }()
		go func() { defer copiers.Done(); io.Copy(lockedWriter{mu: out.mu, w: ch.Stderr()}, errR) }()
		go func() { io.Copy(inW, ch); inW.Close() }()
	}

	p.closers = closers
	go func() {
		defer close(p.done)
		err := cmd.Wait()
		// A background process that inherited the output keeps the pipes
		// open; the command's own output is already in them, so give the
		// copiers a moment and then let go.
		drained := make(chan struct{})
		go func() { copiers.Wait(); close(drained) }()
		select {
		case <-drained:
		case <-time.After(2 * time.Second):
		}
		for _, c := range closers {
			c()
		}
		status := 0
		if err != nil {
			status = 255
			if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() >= 0 {
				status = ee.ExitCode()
			} else if ok {
				if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
					status = 128 + int(ws.Signal())
				}
			}
		}
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
		ch.Close()
	}()
	return p, nil
}
