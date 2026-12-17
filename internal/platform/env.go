package platform

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	loginPathMarker = "__LITEPASEO_DESKTOP_PATH__="
	loginPathMaxOut = 64 * 1024
)

// ResolveLoginPATH runs the user's login shell once with a short timeout to obtain
// the PATH available in interactive terminal sessions (for finding pi, git, node, etc.),
// falling back safely to inherited PATH + standard user/system directories.
func ResolveLoginPATH(ctx context.Context, home string) string {
	shell := lookupLoginShell()
	if shell != "" {
		if p, ok := probeLoginShellPATH(ctx, shell); ok {
			return DedupeAbsPath(p, defaultFallbackDirs(home))
		}
	}
	return DedupeAbsPath(os.Getenv("PATH"), defaultFallbackDirs(home))
}

func defaultFallbackDirs(home string) []string {
	dirs := []string{
		filepath.Join(home, ".local", "bin"),
	}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin", "/opt/homebrew/sbin")
	}
	dirs = append(dirs, "/usr/local/bin", "/usr/bin", "/bin")
	return dirs
}

func lookupLoginShell() string {
	// Prefer /etc/passwd on Linux (standard reliable source); macOS uses OpenDirectory so fall back to $SHELL.
	if runtime.GOOS == "linux" {
		if s := shellFromPasswd(os.Getuid()); s != "" && filepath.IsAbs(s) {
			if _, err := os.Stat(s); err == nil {
				return s
			}
		}
	}
	if s := os.Getenv("SHELL"); s != "" && filepath.IsAbs(s) {
		if _, err := os.Stat(s); err == nil {
			return s
		}
	}
	for _, candidate := range []string{"/bin/zsh", "/bin/bash", "/bin/sh"} {
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func shellFromPasswd(uid int) string {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return ""
	}
	defer f.Close()
	uidStr := strconv.Itoa(uid)
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) >= 7 && parts[2] == uidStr {
			return parts[6]
		}
	}
	return ""
}

func probeLoginShellPATH(parentCtx context.Context, shell string) (string, bool) {
	ctx, cancel := context.WithTimeout(parentCtx, 3*time.Second)
	defer cancel()

	// Constant script emitting a NUL-delimited marker so login banners/MOTDs are ignored.
	script := `printf '\0` + loginPathMarker + `%s\0' "$PATH"`
	cmd := exec.CommandContext(ctx, shell, "-lc", script)
	cmd.Stdin = nil
	var out limitedBuffer
	out.limit = loginPathMaxOut
	cmd.Stdout = &out
	cmd.Stderr = io.Discard

	if err := cmd.Run(); err != nil {
		return "", false
	}
	return extractMarkedPATH(out.Bytes())
}

func extractMarkedPATH(data []byte) (string, bool) {
	needle := []byte("\x00" + loginPathMarker)
	idx := bytes.LastIndex(data, needle)
	if idx < 0 {
		return "", false
	}
	rest := data[idx+len(needle):]
	end := bytes.IndexByte(rest, 0)
	if end < 0 {
		return "", false
	}
	val := string(rest[:end])
	if val == "" {
		return "", false
	}
	return val, true
}

// DedupeAbsPath keeps unique absolute directories from rawPath followed by extras.
func DedupeAbsPath(rawPath string, extras []string) string {
	seen := make(map[string]struct{})
	var out []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" || !filepath.IsAbs(dir) {
			return
		}
		clean := filepath.Clean(dir)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	for _, entry := range filepath.SplitList(rawPath) {
		add(entry)
	}
	for _, entry := range extras {
		add(entry)
	}
	return strings.Join(out, string(os.PathListSeparator))
}

// PrependPATH prepends absolute directories ahead of basePATH, deduplicating entries.
func PrependPATH(basePATH string, dirs ...string) string {
	prefix := strings.Join(dirs, string(os.PathListSeparator))
	if basePATH == "" {
		return DedupeAbsPath(prefix, nil)
	}
	return DedupeAbsPath(prefix+string(os.PathListSeparator)+basePATH, nil)
}

// SanitizedServiceEnv constructs a clean environment for managed npm/Paseo/LitePaseo child processes.
func SanitizedServiceEnv(baseEnv []string, effectivePATH string, overrides map[string]string) []string {
	drop := map[string]bool{
		"NODE_OPTIONS":          true,
		"NPM_CONFIG_PREFIX":     true,
		"npm_config_prefix":     true,
		"NPM_CONFIG_USERCONFIG": true,
		"npm_config_userconfig": true,
		"PASEO_HOST":            true,
		"PASEO_HOME":            true,
		"LITEPASEO_BIND":            true,
		"LITEPASEO_PORT":            true,
		"LITEPASEO_HOME":            true,
		"LITEPASEO_DATA_DIR":        true,
		"LITEPASEO_AUTO_LOCAL_HOST": true,
		"LITEPASEO_LOCAL_LOGIN":     true,
		"PATH":                  true,
	}

	env := make([]string, 0, len(baseEnv)+len(overrides)+2)
	for _, kv := range baseEnv {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if drop[k] {
			continue
		}
		if _, replaced := overrides[k]; replaced {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "PATH="+effectivePATH)
	for k, v := range overrides {
		env = append(env, k+"="+v)
	}
	return env
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.limit - l.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			l.buf.Write(p[:rem])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) Bytes() []byte { return l.buf.Bytes() }
