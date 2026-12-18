package runtime

import (
	"fmt"
	"net/url"
	"path"
	"strings"
	"time"
)

// ProgressEvent describes a live, structured progress snapshot during Node.js
// bootstrap or LitePaseo + Paseo release staging.
type ProgressEvent struct {
	StepIndex     int
	StepTotal     int
	StepLabel     string
	Detail        string
	Percent       float32
	Indeterminate bool
	Elapsed       time.Duration
	Completed     []string
}

// Summary formats a compact single-line summary suitable for logs or fallback text.
func (p ProgressEvent) Summary() string {
	var b strings.Builder
	if p.StepIndex > 0 && p.StepTotal > 0 {
		fmt.Fprintf(&b, "[%d/%d] ", p.StepIndex, p.StepTotal)
	}
	b.WriteString(p.StepLabel)
	if p.Detail != "" {
		b.WriteString(" — ")
		b.WriteString(p.Detail)
	}
	return b.String()
}

// FormatDuration formats an elapsed duration concisely (e.g. "0s", "14s", "1m 12s").
func FormatDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Round(time.Second) / time.Second)
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	rem := secs % 60
	return fmt.Sprintf("%dm %02ds", mins, rem)
}

// FormatBytes formats a byte count concisely (e.g. "14.2 MB").
func FormatBytes(n int64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * 1024.0
	)
	f := float64(n)
	switch {
	case f >= mb:
		return fmt.Sprintf("%.1f MB", f/mb)
	case f >= kb:
		return fmt.Sprintf("%.0f KB", f/kb)
	default:
		return fmt.Sprintf("%d B", n)
	}
}

// extractPackageFromRegistryURL extracts a human-readable package name from an
// npm registry metadata URL or tarball URL, e.g.:
//   - "https://registry.npmjs.org/@getpaseo%2fclient" -> "@getpaseo/client"
//   - "https://registry.npmjs.org/hono/-/hono-4.7.1.tgz" -> "hono"
//   - "https://registry.npmjs.org/@vue/runtime-core/-/runtime-core-3.5.1.tgz" -> "@vue/runtime-core"
func extractPackageFromRegistryURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Path == "" {
		return ""
	}
	// Strip tarball suffix "/-/foo-1.2.3.tgz" if present.
	p := u.EscapedPath()
	if idx := strings.Index(p, "/-/"); idx >= 0 {
		p = p[:idx]
	}
	p = strings.Trim(p, "/")
	if p == "" {
		return ""
	}
	decoded, err := url.PathUnescape(p)
	if err != nil {
		decoded = p
	}
	decoded = strings.Trim(decoded, "/")
	// Strip any registry base prefix before the package segment if a custom mirror
	// has path segments (e.g. "/npm/hono" -> "hono", "/npm/@scope/pkg" -> "@scope/pkg").
	parts := strings.Split(decoded, "/")
	if len(parts) >= 2 && strings.HasPrefix(parts[len(parts)-2], "@") {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return path.Base(decoded)
}
