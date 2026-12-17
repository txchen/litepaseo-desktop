package platform

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var ErrAlreadyRunning = errors.New("another litepaseo-desktop instance is already running")

// InstanceLock holds an exclusive non-blocking flock on S/instance.lock for the process lifetime.
type InstanceLock struct {
	file *os.File
}

func AcquireInstanceLock(lockPath string) (*InstanceLock, error) {
	if err := EnsurePrivateDir(filepath.Dir(lockPath)); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrAlreadyRunning
		}
		return nil, fmt.Errorf("flock %s: %w", lockPath, err)
	}
	return &InstanceLock{file: f}, nil
}

func (l *InstanceLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}

// ActivateServer listens on a private same-UID Unix domain socket for "show" activation messages.
type ActivateServer struct {
	sockPath string
	ln       *net.UnixListener
}

func StartActivateServer(sockPath string, onShow func()) (*ActivateServer, error) {
	if err := EnsurePrivateDir(filepath.Dir(sockPath)); err != nil {
		return nil, err
	}
	// Only the lock holder calls StartActivateServer, so removing a stale socket is safe.
	_ = os.Remove(sockPath)

	addr, err := net.ResolveUnixAddr("unix", sockPath)
	if err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", addr)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(sockPath)
		return nil, err
	}

	srv := &ActivateServer{sockPath: sockPath, ln: ln}
	go srv.serve(onShow)
	return srv, nil
}

func (s *ActivateServer) serve(onShow func()) {
	expectedUID := uint32(os.Getuid())
	for {
		conn, err := s.ln.AcceptUnix()
		if err != nil {
			return
		}
		go func(c *net.UnixConn) {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			uid, err := peerUID(c)
			if err != nil || uid != expectedUID {
				return
			}
			line, err := bufio.NewReader(c).ReadString('\n')
			if err != nil && line == "" {
				return
			}
			if strings.TrimSpace(line) == "show" {
				if onShow != nil {
					onShow()
				}
				_, _ = c.Write([]byte("ok\n"))
			}
		}(conn)
	}
}

func (s *ActivateServer) Close() error {
	if s == nil || s.ln == nil {
		return nil
	}
	err := s.ln.Close()
	_ = os.Remove(s.sockPath)
	s.ln = nil
	return err
}

// NotifyRunningInstance sends a "show" signal to an already-running instance, retrying briefly during startup.
func NotifyRunningInstance(sockPath string) error {
	deadline := time.Now().Add(3 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
		if err != nil {
			lastErr = err
			time.Sleep(150 * time.Millisecond)
			continue
		}
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		_, err = conn.Write([]byte("show\n"))
		if err == nil {
			reply, rerr := bufio.NewReader(conn).ReadString('\n')
			_ = conn.Close()
			if rerr == nil && strings.TrimSpace(reply) == "ok" {
				return nil
			}
			lastErr = rerr
		} else {
			_ = conn.Close()
			lastErr = err
		}
		time.Sleep(150 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("activation timed out")
	}
	return lastErr
}
