package services

import (
	"context"
	"net"
	"path/filepath"
	"testing"
)

func TestValidateLoopbackURL(t *testing.T) {
	u, port, err := ValidateLoopbackURL("http://127.0.0.1:8787/")
	if err != nil || u != "http://127.0.0.1:8787" || port != 8787 {
		t.Fatalf("unexpected result u=%q port=%d err=%v", u, port, err)
	}

	bad := []string{
		"https://127.0.0.1:8787",
		"http://0.0.0.0:8787",
		"http://example.com:8787",
		"http://user:pass@127.0.0.1:8787",
		"http://127.0.0.1:8787/extra",
		"http://127.0.0.1:8787/?a=1",
		"http://127.0.0.1",
	}
	for _, raw := range bad {
		if _, _, err := ValidateLoopbackURL(raw); err == nil {
			t.Errorf("expected error for %q", raw)
		}
	}
}

func TestEvaluateActivityJSON(t *testing.T) {
	idle := []byte(`[{"status":"idle","waitingOn":null},{"status":"closed","waitingOn":0}]`)
	rep := EvaluateActivityJSON(idle)
	if !rep.SafeToStop || rep.TotalAgents != 2 {
		t.Fatalf("expected safe idle report, got %+v", rep)
	}

	busy := []byte(`[{"status":"idle","waitingOn":null},{"status":"running","waitingOn":null}]`)
	rep = EvaluateActivityJSON(busy)
	if rep.SafeToStop || rep.ActiveAgents != 1 {
		t.Fatalf("expected busy report, got %+v", rep)
	}

	waiting := []byte(`[{"status":"idle","waitingOn":1}]`)
	rep = EvaluateActivityJSON(waiting)
	if rep.SafeToStop || rep.WaitingAgents != 1 {
		t.Fatalf("expected waiting report, got %+v", rep)
	}

	unknown := []byte(`[{"status":"mystery","waitingOn":null}]`)
	rep = EvaluateActivityJSON(unknown)
	if rep.SafeToStop {
		t.Fatalf("expected fail-closed on unknown status, got %+v", rep)
	}
}

func TestControlSocketStatusAndTicket(t *testing.T) {
	dir := t.TempDir()
	sock := filepath.Join(dir, "control.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 64)
				n, _ := conn.Read(buf)
				switch string(buf[:n]) {
				case "status":
					_, _ = conn.Write([]byte(`{"ready":true,"url":"http://127.0.0.1:8787","version":"0.20.2","pid":123,"workerPid":124,"restarts":0}`))
				case "login-ticket":
					_, _ = conn.Write([]byte(`{"ticket":"abc123","expiresIn":30}`))
				}
			}(c)
		}
	}()

	st, err := QueryLitePaseoStatus(context.Background(), sock)
	if err != nil || !st.Ready || st.Version != "0.20.2" {
		t.Fatalf("unexpected status: %+v err=%v", st, err)
	}
	tk, err := RequestLoginTicket(context.Background(), sock)
	if err != nil || tk.Ticket != "abc123" || tk.ExpiresIn != 30 {
		t.Fatalf("unexpected ticket: %+v err=%v", tk, err)
	}
}
