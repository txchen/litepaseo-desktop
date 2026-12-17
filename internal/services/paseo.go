package services

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/txchen/litepaseo-desktop/internal/platform"
	lpruntime "github.com/txchen/litepaseo-desktop/internal/runtime"
)

// PaseoDaemonStatus matches relevant fields from `paseo daemon status --home <dir> --json`.
type PaseoDaemonStatus struct {
	Home             string `json:"home"`
	PID              *int   `json:"pid"`
	WorkerPID        *int   `json:"workerPid"`
	Listen           string `json:"listen"`
	ConfiguredListen string `json:"configuredListen"`
	ServerID         string `json:"serverId"`
	LocalDaemon      string `json:"localDaemon"`
	DaemonVersion    string `json:"daemonVersion"`
	LogPath          string `json:"logPath"`
	ConnectedDaemon  string `json:"connectedDaemon"`
}

func (s PaseoDaemonStatus) IsRunning() bool {
	return s.LocalDaemon == "running"
}

func (s PaseoDaemonStatus) IsStopped() bool {
	return s.LocalDaemon == "stopped"
}

// ActivityReport summarizes active Paseo agents for safe shutdown / upgrade gating.
type ActivityReport struct {
	TotalAgents   int
	ActiveAgents  int
	WaitingAgents int
	SafeToStop    bool
	Reason        string
}

type paseoAgentRow struct {
	Status     string `json:"status"`
	WaitingOn  any    `json:"waitingOn"`
	Background any    `json:"background"`
}

// QueryPaseoStatus executes `node <paseo-entry> daemon status --home <paseoHome> --json`.
func QueryPaseoStatus(ctx context.Context, node lpruntime.NodeRuntime, rel *lpruntime.Release, paseoHome, loginPATH string) (PaseoDaemonStatus, error) {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(qCtx,
		node.NodePath,
		filepath.Join(rel.Dir, rel.Manifest.PaseoCLIEntry),
		"daemon", "status",
		"--home", paseoHome,
		"--json",
	)
	cmd.Env = serviceEnv(node, rel, loginPATH, nil)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		return PaseoDaemonStatus{}, fmt.Errorf("paseo daemon status: %w", err)
	}
	var st PaseoDaemonStatus
	if err := json.Unmarshal(out, &st); err != nil {
		return PaseoDaemonStatus{}, fmt.Errorf("decode paseo daemon status: %w", err)
	}
	if st.LocalDaemon != "running" && st.LocalDaemon != "stopped" {
		return PaseoDaemonStatus{}, fmt.Errorf("unknown paseo localDaemon state %q", st.LocalDaemon)
	}
	return st, nil
}

// CheckPaseoActivity runs `paseo ls --home <paseoHome> --global --all --json` and fails closed on any running/waiting agent or error.
func CheckPaseoActivity(ctx context.Context, node lpruntime.NodeRuntime, rel *lpruntime.Release, paseoHome, loginPATH string) ActivityReport {
	qCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	cmd := exec.CommandContext(qCtx,
		node.NodePath,
		filepath.Join(rel.Dir, rel.Manifest.PaseoCLIEntry),
		"ls",
		"--home", paseoHome,
		"--global",
		"--all",
		"--json",
	)
	cmd.Env = serviceEnv(node, rel, loginPATH, nil)
	cmd.Stdin = nil
	out, err := cmd.Output()
	if err != nil {
		return ActivityReport{
			SafeToStop: false,
			Reason:     fmt.Sprintf("could not check active agents: %v", err),
		}
	}
	return EvaluateActivityJSON(out)
}

// EvaluateActivityJSON parses `paseo ls --json` output and determines whether stopping Paseo is safe.
func EvaluateActivityJSON(data []byte) ActivityReport {
	var rows []paseoAgentRow
	if err := json.Unmarshal(data, &rows); err != nil {
		return ActivityReport{
			SafeToStop: false,
			Reason:     fmt.Sprintf("unrecognized agent list format: %v", err),
		}
	}
	rep := ActivityReport{TotalAgents: len(rows), SafeToStop: true}
	for _, r := range rows {
		st := strings.ToLower(strings.TrimSpace(r.Status))
		if isNonZeroWaiting(r.WaitingOn) {
			rep.WaitingAgents++
			rep.SafeToStop = false
			continue
		}
		switch st {
		case "idle", "closed":
			// Safe
		case "running", "starting", "thinking", "waiting", "pending":
			rep.ActiveAgents++
			rep.SafeToStop = false
		default:
			// Fail closed on unknown status values.
			rep.ActiveAgents++
			rep.SafeToStop = false
		}
	}
	if !rep.SafeToStop {
		rep.Reason = fmt.Sprintf("%d running, %d waiting agent(s)", rep.ActiveAgents, rep.WaitingAgents)
	}
	return rep
}

func isNonZeroWaiting(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case float64:
		return x != 0
	case bool:
		return x
	case string:
		return strings.TrimSpace(x) != "" && strings.TrimSpace(x) != "0"
	default:
		// Non-empty object/slice waiting indicator -> fail closed.
		b, err := json.Marshal(v)
		if err != nil {
			return true
		}
		s := strings.TrimSpace(string(b))
		return s != "null" && s != "0" && s != "false" && s != "[]" && s != "{}" && s != `""`
	}
}

// StartPaseoDaemon launches `paseo daemon run --home <paseoHome>` as a foreground managed child process.
func StartPaseoDaemon(node lpruntime.NodeRuntime, rel *lpruntime.Release, paseoHome, loginPATH string) (*platform.ManagedProcess, error) {
	cmd := exec.Command(
		node.NodePath,
		filepath.Join(rel.Dir, rel.Manifest.PaseoCLIEntry),
		"daemon", "run",
		"--home", paseoHome,
	)
	cmd.Env = serviceEnv(node, rel, loginPATH, nil)
	return platform.StartManagedProcess("paseo-daemon", cmd)
}

// StartLitePaseo launches `litepaseo serve` as a foreground managed child process with local desktop opt-in flags.
func StartLitePaseo(node lpruntime.NodeRuntime, rel *lpruntime.Release, loginPATH string, port int, paseoEndpoint string) (*platform.ManagedProcess, error) {
	overrides := map[string]string{
		"LITEPASEO_BIND":        "127.0.0.1",
		"LITEPASEO_PORT":        fmt.Sprintf("%d", port),
		"LITEPASEO_LOCAL_LOGIN": "1",
	}
	if paseoEndpoint != "" {
		overrides["LITEPASEO_AUTO_LOCAL_HOST"] = paseoEndpoint
	}
	cmd := exec.Command(
		node.NodePath,
		filepath.Join(rel.Dir, rel.Manifest.LitePaseoEntry),
		"serve",
	)
	cmd.Env = serviceEnv(node, rel, loginPATH, overrides)
	return platform.StartManagedProcess("litepaseo", cmd)
}

func serviceEnv(node lpruntime.NodeRuntime, rel *lpruntime.Release, loginPATH string, overrides map[string]string) []string {
	effectivePATH := platform.PrependPATH(
		loginPATH,
		node.BinDir,
		filepath.Join(rel.Dir, "node_modules", ".bin"),
	)
	return platform.SanitizedServiceEnv(os.Environ(), effectivePATH, overrides)
}
