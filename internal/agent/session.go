package agent

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
)

const (
	// readBuffer is how much of an agent's output is handed over at once.
	readBuffer = 32 << 10
	// stopGrace is how long an agent gets to leave after being hung up on.
	stopGrace = 2 * time.Second
	// maxSide bounds a terminal's width and height.
	maxSide = 1000
)

// ErrStopped is returned for input to a session that has ended.
var ErrStopped = errors.New("the agent has stopped")

type (
	// Session is a running agent and the terminal it runs in.
	Session interface {
		// Write types into the terminal.
		Write(data []byte) error
		// Resize tells the agent the terminal changed size.
		Resize(cols, rows int) error
		// Stop ends the agent. It is safe to call twice.
		Stop()
	}

	session struct {
		_       struct{}
		cmd     *exec.Cmd
		tty     *os.File
		done    chan struct{}
		mu      sync.Mutex
		stopped bool
	}
)

var _ Session = (*session)(nil)

// size clamps what the frontend says the terminal measures.
func size(cols, rows int) *pty.Winsize {
	clamp := func(n, fallback int) uint16 {
		if n < 1 {
			n = fallback
		}

		return uint16(min(n, maxSide))
	}

	return &pty.Winsize{Cols: clamp(cols, 80), Rows: clamp(rows, 24)}
}

// startSession runs argv in a new terminal. cleanup runs once the agent has
// gone, before req.Exit is told.
func startSession(argv, env []string, req *Request, cleanup func()) (*session, error) {
	cmd := exec.Command(argv[0], argv[1:]...) //nolint:gosec,noctx // argv is a built-in preset's or the reader's own config's, never a tour's; the session outlives the request
	cmd.Dir = req.Dir
	cmd.Env = env

	// The agent leads a session of its own, so hanging up reaches everything
	// it started and nothing of Docent's.
	tty, err := pty.StartWithSize(cmd, size(req.Cols, req.Rows))
	if err != nil {
		return nil, fmt.Errorf("opening a terminal: %w", err)
	}

	s := &session{cmd: cmd, tty: tty, done: make(chan struct{})}

	go func() {
		buf := make([]byte, readBuffer)

		for {
			n, readErr := tty.Read(buf)
			if n > 0 && req.Output != nil {
				req.Output(append([]byte(nil), buf[:n]...))
			}

			// The terminal reports an error once the agent has closed its end.
			if readErr != nil {
				break
			}
		}

		code := 0

		if waitErr := cmd.Wait(); waitErr != nil {
			code = -1

			var exit *exec.ExitError
			if errors.As(waitErr, &exit) {
				code = exit.ExitCode()
			}
		}

		s.mu.Lock()
		s.stopped = true
		s.mu.Unlock()

		_ = tty.Close() //nolint:errcheck // the agent has gone; there is nothing left to flush

		cleanup()
		close(s.done)

		if req.Exit != nil {
			req.Exit(code)
		}
	}()

	return s, nil
}

func (s *session) Write(data []byte) error {
	s.mu.Lock()
	stopped := s.stopped
	s.mu.Unlock()

	if stopped {
		return ErrStopped
	}

	if _, err := s.tty.Write(data); err != nil {
		return fmt.Errorf("typing to the agent: %w", err)
	}

	return nil
}

func (s *session) Resize(cols, rows int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopped {
		return ErrStopped
	}

	if err := pty.Setsize(s.tty, size(cols, rows)); err != nil {
		return fmt.Errorf("resizing the agent's terminal: %w", err)
	}

	return nil
}

func (s *session) Stop() {
	s.mu.Lock()
	already := s.stopped
	s.stopped = true
	s.mu.Unlock()

	if already {
		return
	}

	// Hang up on the agent's whole process group, as closing a terminal
	// window would, and insist if it hasn't gone after a moment.
	signal := func(sig syscall.Signal) {
		if s.cmd.Process != nil {
			_ = syscall.Kill(-s.cmd.Process.Pid, sig) //nolint:errcheck // it may already have gone
		}
	}

	signal(syscall.SIGHUP)

	select {
	case <-s.done:
	case <-time.After(stopGrace):
		signal(syscall.SIGKILL)
		<-s.done
	}
}
