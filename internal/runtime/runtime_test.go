package runtime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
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
