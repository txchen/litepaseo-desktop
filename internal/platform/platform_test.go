package platform

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExtractMarkedPATH(t *testing.T) {
	raw := []byte("Welcome banner\n\x00__LITEPASEO_DESKTOP_PATH__=/usr/local/bin:/home/u/.local/bin\x00trailing")
	got, ok := extractMarkedPATH(raw)
	if !ok {
		t.Fatal("expected marker match")
	}
	if got != "/usr/local/bin:/home/u/.local/bin" {
		t.Fatalf("got %q", got)
	}
}

func TestDedupeAbsPath(t *testing.T) {
	got := DedupeAbsPath("relative:/usr/bin:/usr/bin:/usr/local/bin/", []string{"/usr/bin", "/opt/bin"})
	want := "/usr/bin:/usr/local/bin:/opt/bin"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestAtomicSymlinkAndFile(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "state.json")
	if err := WriteFileAtomic(f, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(f)
	if err != nil || string(b) != "hello" {
		t.Fatalf("unexpected content %q err=%v", string(b), err)
	}

	link := filepath.Join(dir, "current")
	if err := AtomicSymlink("releases/a", link); err != nil {
		t.Fatal(err)
	}
	if err := AtomicSymlink("releases/b", link); err != nil {
		t.Fatal(err)
	}
	target, err := os.Readlink(link)
	if err != nil || target != "releases/b" {
		t.Fatalf("got target %q err=%v", target, err)
	}
}

func TestInstanceLockAndActivateSocket(t *testing.T) {
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "instance.lock")
	sockPath := filepath.Join(dir, "activate.sock")

	l1, err := AcquireInstanceLock(lockPath)
	if err != nil {
		t.Fatalf("first lock failed: %v", err)
	}
	defer l1.Release()

	if _, err := AcquireInstanceLock(lockPath); err != ErrAlreadyRunning {
		t.Fatalf("expected ErrAlreadyRunning, got %v", err)
	}

	called := make(chan struct{}, 1)
	srv, err := StartActivateServer(sockPath, func() { called <- struct{}{} })
	if err != nil {
		t.Fatalf("start activate server: %v", err)
	}
	defer srv.Close()

	if err := NotifyRunningInstance(sockPath); err != nil {
		t.Fatalf("notify failed: %v", err)
	}
	select {
	case <-called:
	default:
		t.Fatal("expected show callback to fire")
	}
}
