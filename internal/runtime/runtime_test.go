package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSatisfiesMinNodeVersion(t *testing.T) {
	cases := []struct {
		ver  string
		want bool
	}{
		{"v24.11.0", true},
		{"v24.24.0", true},
		{"v26.1.0", true},
		{"24.10.9", false},
		{"v22.16.0", false},
		{"bad", false},
	}
	for _, tc := range cases {
		if got := SatisfiesMinNodeVersion(tc.ver); got != tc.want {
			t.Errorf("SatisfiesMinNodeVersion(%q) = %v, want %v", tc.ver, got, tc.want)
		}
	}
}

func TestResolveCompatibleLatest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/litepaseo/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":    "litepaseo",
				"version": "0.20.2",
				"dependencies": map[string]string{
					"@getpaseo/protocol": "0.21.1",
				},
				"dist": map[string]string{"integrity": "sha512-lp"},
			})
		case "/@getpaseo%2fcli/0.21.1":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name":    "@getpaseo/cli",
				"version": "0.21.1",
				"dependencies": map[string]string{
					"@getpaseo/protocol": "0.21.1",
				},
				"dist": map[string]string{"integrity": "sha512-cli"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pair, err := ResolveCompatibleLatest(context.Background(), srv.URL, "")
	if err != nil {
		t.Fatalf("ResolveCompatibleLatest failed: %v", err)
	}
	if pair.LitePaseoVersion != "0.20.2" || pair.PaseoCLIVersion != "0.21.1" || pair.ProtocolVersion != "0.21.1" {
		t.Fatalf("unexpected pair: %+v", pair)
	}
}

func TestResolveCompatibleLatestRejectsRange(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/litepaseo/latest", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"name":    "litepaseo",
			"version": "0.20.2",
			"dependencies": map[string]string{
				"@getpaseo/protocol": "^0.21.1",
			},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	if _, err := ResolveCompatibleLatest(context.Background(), srv.URL, ""); err == nil {
		t.Fatal("expected error for non-exact protocol range")
	}
}

func TestExtractPackageFromRegistryURL(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"https://registry.npmjs.org/hono", "hono"},
		{"https://registry.npmjs.org/@getpaseo%2fclient", "@getpaseo/client"},
		{"https://registry.npmjs.org/serve-static/-/serve-static-2.2.1.tgz", "serve-static"},
		{"https://registry.npmjs.org/@vue/runtime-core/-/runtime-core-3.5.1.tgz", "@vue/runtime-core"},
		{"https://mirror.example.com/npm/@agentclientprotocol/sdk/-/sdk-1.4.0.tgz", "@agentclientprotocol/sdk"},
	}
	for _, tc := range cases {
		if got := extractPackageFromRegistryURL(tc.raw); got != tc.want {
			t.Errorf("extractPackageFromRegistryURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestParseNPMProgressLines(t *testing.T) {
	if pkg, ok := parseLockfileProgressLine("npm http fetch GET 200 https://registry.npmjs.org/@getpaseo%2fcli 116ms (cache updated)"); !ok || pkg != "@getpaseo/cli" {
		t.Fatalf("parseLockfileProgressLine got (%q, %v), want (@getpaseo/cli, true)", pkg, ok)
	}
	if _, ok := parseLockfileProgressLine("added 372 packages in 5s"); ok {
		t.Fatal("expected non-http line to return ok=false")
	}

	ev := parseCIProgressLine("npm http cache serve-static@https://registry.npmjs.org/serve-static/-/serve-static-2.2.1.tgz 0ms (cache hit)")
	if ev.Kind != ciLineCacheHit || ev.Package != "serve-static" {
		t.Fatalf("unexpected cache hit event: %+v", ev)
	}

	ev = parseCIProgressLine("npm http fetch GET 200 https://registry.npmjs.org/@getpaseo/cli/-/cli-0.21.6.tgz 140ms (cache updated)")
	if ev.Kind != ciLineFetch || ev.Package != "@getpaseo/cli" {
		t.Fatalf("unexpected fetch event: %+v", ev)
	}

	ev = parseCIProgressLine("npm info run node-pty@1.2.0-beta.15 install node_modules/node-pty node scripts/prebuild.js || node-gyp rebuild")
	if ev.Kind != ciLineScriptStart || ev.ScriptLabel != "node-pty@1.2.0-beta.15 (install)" {
		t.Fatalf("unexpected script start event: %+v", ev)
	}

	ev = parseCIProgressLine("npm info run node-pty@1.2.0-beta.15 install { code: 0, signal: null }")
	if ev.Kind != ciLineScriptDone || ev.ScriptKey != "node-pty@1.2.0-beta.15 install" {
		t.Fatalf("unexpected script done event: %+v", ev)
	}
}

func TestCountLockfilePackages(t *testing.T) {
	lockJSON := []byte(`{
		"packages": {
			"": {"name": "root"},
			"node_modules/hono": {},
			"node_modules/@esbuild/linux-x64": {"os": ["linux"], "cpu": ["x64"]},
			"node_modules/@esbuild/darwin-arm64": {"os": ["darwin"], "cpu": ["arm64"]},
			"node_modules/fsevents": {"os": ["darwin"]},
			"node_modules/non-win": {"os": ["!win32"]}
		}
	}`)
	if got := countLockfilePackages(lockJSON, "linux", "amd64"); got != 3 {
		t.Fatalf("linux/amd64 count = %d, want 3", got)
	}
	if got := countLockfilePackages(lockJSON, "darwin", "arm64"); got != 4 {
		t.Fatalf("darwin/arm64 count = %d, want 4", got)
	}
}

func TestFormatHelpers(t *testing.T) {
	if got := FormatDuration(0); got != "0s" {
		t.Errorf("FormatDuration(0) = %q", got)
	}
	if got := FormatDuration(72 * time.Second); got != "1m 12s" {
		t.Errorf("FormatDuration(72s) = %q", got)
	}
	if got := FormatBytes(15 * 1024 * 1024); got != "15.0 MB" {
		t.Errorf("FormatBytes(15MB) = %q", got)
	}
}
