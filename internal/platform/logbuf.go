package platform

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxRingLines    = 300
	maxEventLogSize = 512 * 1024
)

// EventLog stores sanitized timestamped operational events in memory and on disk.
type EventLog struct {
	mu      sync.Mutex
	path    string
	lines   []string
	onEvent func()
}

func NewEventLog(path string) *EventLog {
	return &EventLog{
		path:  path,
		lines: make([]string, 0, maxRingLines),
	}
}

func (l *EventLog) SetOnEvent(fn func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.onEvent = fn
}

func (l *EventLog) Infof(format string, args ...any) {
	l.append("INFO", fmt.Sprintf(format, args...))
}

func (l *EventLog) Warnf(format string, args ...any) {
	l.append("WARN", fmt.Sprintf(format, args...))
}

func (l *EventLog) Errorf(format string, args ...any) {
	l.append("ERROR", fmt.Sprintf(format, args...))
}

func (l *EventLog) Lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.lines))
	copy(out, l.lines)
	return out
}

func (l *EventLog) append(level, msg string) {
	line := fmt.Sprintf("%s [%s] %s", time.Now().Format("15:04:05"), level, msg)

	l.mu.Lock()
	if len(l.lines) >= maxRingLines {
		copy(l.lines, l.lines[1:])
		l.lines[len(l.lines)-1] = line
	} else {
		l.lines = append(l.lines, line)
	}
	cb := l.onEvent
	l.appendFileLocked(line)
	l.mu.Unlock()

	if cb != nil {
		cb()
	}
}

func (l *EventLog) appendFileLocked(line string) {
	if l.path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(l.path), 0o700)
	if info, err := os.Stat(l.path); err == nil && info.Size() >= maxEventLogSize {
		_ = os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(time.Now().Format(time.RFC3339) + " " + line + "\n")
}
