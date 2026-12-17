package platform

import (
	"fmt"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// ManagedProcess wraps a foreground child process started and owned by LitePaseo Desktop.
type ManagedProcess struct {
	Name      string
	PID       int
	StartedAt time.Time

	cmd  *exec.Cmd
	done chan error

	mu      sync.Mutex
	exited  bool
	exitErr error
}

func StartManagedProcess(name string, cmd *exec.Cmd) (*ManagedProcess, error) {
	if cmd.Stdout == nil {
		cmd.Stdout = io.Discard
	}
	if cmd.Stderr == nil {
		cmd.Stderr = io.Discard
	}
	cmd.Stdin = nil
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", name, err)
	}
	mp := &ManagedProcess{
		Name:      name,
		PID:       cmd.Process.Pid,
		StartedAt: time.Now(),
		cmd:       cmd,
		done:      make(chan error, 1),
	}
	go func() {
		err := cmd.Wait()
		mp.mu.Lock()
		mp.exited = true
		mp.exitErr = err
		mp.mu.Unlock()
		mp.done <- err
		close(mp.done)
	}()
	return mp, nil
}

func (p *ManagedProcess) Done() <-chan error {
	return p.done
}

func (p *ManagedProcess) Running() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return !p.exited
}

// StopGracefully sends SIGTERM to the owned child process and waits up to timeout.
func (p *ManagedProcess) StopGracefully(timeout time.Duration) error {
	if p == nil {
		return nil
	}
	if !p.Running() {
		return nil
	}
	if err := p.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		if !p.Running() {
			return nil
		}
		return fmt.Errorf("SIGTERM %s (pid %d): %w", p.Name, p.PID, err)
	}
	select {
	case <-p.done:
		return nil
	case <-time.After(timeout):
		return fmt.Errorf("%s (pid %d) did not exit within %s after SIGTERM", p.Name, p.PID, timeout)
	}
}
