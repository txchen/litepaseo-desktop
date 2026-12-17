package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	controlSocketTimeout = 2 * time.Second
	controlSocketMaxRead = 64 * 1024
)

// LitePaseoStatus matches the JSON response from ~/.litepaseo/control.sock "status".
type LitePaseoStatus struct {
	Ready     bool   `json:"ready"`
	URL       string `json:"url"`
	Version   string `json:"version"`
	StartedAt string `json:"startedAt"`
	PID       int    `json:"pid"`
	WorkerPID int    `json:"workerPid"`
	Restarts  int    `json:"restarts"`
	LastError string `json:"lastError,omitempty"`
}

// LoginTicketReply matches the JSON response from ~/.litepaseo/control.sock "login-ticket".
type LoginTicketReply struct {
	Ticket    string `json:"ticket,omitempty"`
	ExpiresIn int    `json:"expiresIn,omitempty"`
	Error     string `json:"error,omitempty"`
}

// AuthState matches GET /api/auth response.
type AuthState struct {
	Authenticated bool `json:"authenticated"`
	TOTP          bool `json:"totp"`
}

// HealthState matches GET /api/health response.
type HealthState struct {
	OK      bool   `json:"ok"`
	Version string `json:"version"`
	Waiting int    `json:"waiting"`
}

// HostSummary matches relevant fields from GET /api/hosts response.
type HostSummary struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	State string `json:"state"`
	URL   string `json:"url"`
}

var ErrControlSocketNotFound = errors.New("litepaseo control socket not found")

// QueryLitePaseoStatus connects to controlSock, writes literal "status", half-closes writes, and reads one JSON reply.
func QueryLitePaseoStatus(ctx context.Context, controlSock string) (*LitePaseoStatus, error) {
	raw, err := sendControlCommand(ctx, controlSock, "status")
	if err != nil {
		return nil, err
	}
	var st LitePaseoStatus
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("decode litepaseo control status: %w", err)
	}
	return &st, nil
}

// RequestLoginTicket requests a single-use loopback login ticket over the private control socket.
func RequestLoginTicket(ctx context.Context, controlSock string) (LoginTicketReply, error) {
	raw, err := sendControlCommand(ctx, controlSock, "login-ticket")
	if err != nil {
		return LoginTicketReply{}, err
	}
	var reply LoginTicketReply
	if err := json.Unmarshal(raw, &reply); err != nil {
		return LoginTicketReply{}, fmt.Errorf("decode login-ticket reply: %w", err)
	}
	return reply, nil
}

func sendControlCommand(ctx context.Context, controlSock, cmd string) ([]byte, error) {
	if _, err := os.Stat(controlSock); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrControlSocketNotFound
		}
		return nil, err
	}

	dialer := &net.Dialer{Timeout: controlSocketTimeout}
	conn, err := dialer.DialContext(ctx, "unix", controlSock)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	uconn, ok := conn.(*net.UnixConn)
	if !ok {
		return nil, errors.New("expected unix socket connection")
	}
	_ = uconn.SetDeadline(time.Now().Add(controlSocketTimeout))

	if _, err := uconn.Write([]byte(cmd)); err != nil {
		return nil, err
	}
	if err := uconn.CloseWrite(); err != nil {
		return nil, err
	}

	data, err := io.ReadAll(io.LimitReader(uconn, controlSocketMaxRead+1))
	if err != nil {
		return nil, err
	}
	if len(data) > controlSocketMaxRead {
		return nil, errors.New("control socket reply exceeded 64 KiB limit")
	}
	return bytes.TrimSpace(data), nil
}

// ValidateLoopbackURL verifies that rawURL is strictly http://127.0.0.1:<port> (or http://localhost:<port>)
// with no credentials, query, fragment, or extra path.
func ValidateLoopbackURL(rawURL string) (string, int, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", 0, fmt.Errorf("parse URL: %w", err)
	}
	if u.Scheme != "http" {
		return "", 0, fmt.Errorf("expected http scheme, got %q", u.Scheme)
	}
	if u.User != nil {
		return "", 0, errors.New("loopback URL must not include credentials")
	}
	if u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", 0, fmt.Errorf("loopback URL must not include path, query or fragment: %q", rawURL)
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" {
		return "", 0, fmt.Errorf("non-loopback host %q", host)
	}
	portStr := u.Port()
	if portStr == "" {
		return "", 0, errors.New("loopback URL missing numeric port")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port %q", portStr)
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), port, nil
}

// ValidateLoopbackEndpoint verifies literal "127.0.0.1:<port>".
func ValidateLoopbackEndpoint(ep string) (string, error) {
	host, portStr, err := net.SplitHostPort(strings.TrimSpace(ep))
	if err != nil {
		return "", fmt.Errorf("invalid endpoint %q: %w", ep, err)
	}
	if host != "127.0.0.1" {
		return "", fmt.Errorf("endpoint %q must bind to literal 127.0.0.1", ep)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("invalid endpoint port %q", portStr)
	}
	return fmt.Sprintf("127.0.0.1:%d", port), nil
}

func directHTTPClient(jar http.CookieJar) *http.Client {
	transport := &http.Transport{
		Proxy: nil, // Never route loopback probes through system HTTP proxies.
		DialContext: (&net.Dialer{
			Timeout: 3 * time.Second,
		}).DialContext,
	}
	return &http.Client{
		Transport: transport,
		Jar:       jar,
		Timeout:   5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// ProbeAuth queries GET /api/auth directly without proxies or redirects.
func ProbeAuth(ctx context.Context, baseURL string) (AuthState, error) {
	client := directHTTPClient(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/auth", nil)
	if err != nil {
		return AuthState{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return AuthState{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return AuthState{}, fmt.Errorf("GET /api/auth returned HTTP %d", resp.StatusCode)
	}
	var st AuthState
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16*1024)).Decode(&st); err != nil {
		return AuthState{}, fmt.Errorf("decode /api/auth: %w", err)
	}
	return st, nil
}

// VerifyManagedHealth redeems a fresh one-time login ticket in an ephemeral in-memory cookie jar,
// checks GET /api/health (verifying ok and expectedVersion) and GET /api/hosts, then logs out cleanly.
func VerifyManagedHealth(ctx context.Context, controlSock, baseURL, expectedVersion string) (HealthState, []HostSummary, error) {
	ticketReply, err := RequestLoginTicket(ctx, controlSock)
	if err != nil {
		return HealthState{}, nil, fmt.Errorf("request health verification ticket: %w", err)
	}
	if ticketReply.Error != "" {
		return HealthState{}, nil, fmt.Errorf("login-ticket refused: %s", ticketReply.Error)
	}
	if ticketReply.Ticket == "" {
		return HealthState{}, nil, errors.New("empty login ticket returned")
	}

	jar, err := cookiejar.New(nil)
	if err != nil {
		return HealthState{}, nil, err
	}
	client := directHTTPClient(jar)

	// 1. Exchange ticket via POST /api/local-login
	payload, _ := json.Marshal(map[string]string{"ticket": ticketReply.Ticket})
	loginReq, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/local-login", bytes.NewReader(payload))
	if err != nil {
		return HealthState{}, nil, err
	}
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", baseURL)
	loginReq.Header.Set("X-LitePaseo", "1")

	loginResp, err := client.Do(loginReq)
	if err != nil {
		return HealthState{}, nil, fmt.Errorf("POST /api/local-login: %w", err)
	}
	_ = loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusNoContent {
		return HealthState{}, nil, fmt.Errorf("POST /api/local-login returned HTTP %d", loginResp.StatusCode)
	}

	// Best-effort logout to leave zero lingering sessions.
	defer func() {
		outCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		logoutReq, err := http.NewRequestWithContext(outCtx, http.MethodPost, baseURL+"/api/logout", nil)
		if err == nil {
			logoutReq.Header.Set("Origin", baseURL)
			logoutReq.Header.Set("X-LitePaseo", "1")
			if r, err := client.Do(logoutReq); err == nil {
				_ = r.Body.Close()
			}
		}
	}()

	// 2. Check GET /api/health
	hReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/health", nil)
	if err != nil {
		return HealthState{}, nil, err
	}
	hResp, err := client.Do(hReq)
	if err != nil {
		return HealthState{}, nil, fmt.Errorf("GET /api/health: %w", err)
	}
	defer hResp.Body.Close()
	if hResp.StatusCode != http.StatusOK {
		return HealthState{}, nil, fmt.Errorf("GET /api/health returned HTTP %d", hResp.StatusCode)
	}
	var health HealthState
	if err := json.NewDecoder(io.LimitReader(hResp.Body, 32*1024)).Decode(&health); err != nil {
		return HealthState{}, nil, fmt.Errorf("decode /api/health: %w", err)
	}
	if !health.OK {
		return HealthState{}, nil, errors.New("litepaseo /api/health reported ok=false")
	}
	if expectedVersion != "" && health.Version != expectedVersion {
		return HealthState{}, nil, fmt.Errorf("litepaseo version mismatch: got %q, expected %q", health.Version, expectedVersion)
	}

	// 3. Check GET /api/hosts (non-fatal if format differs, but return parsed list when available)
	var hosts []HostSummary
	hostsReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/hosts", nil)
	if err == nil {
		if hostsResp, err := client.Do(hostsReq); err == nil {
			defer hostsResp.Body.Close()
			if hostsResp.StatusCode == http.StatusOK {
				_ = json.NewDecoder(io.LimitReader(hostsResp.Body, 256*1024)).Decode(&hosts)
			}
		}
	}

	return health, hosts, nil
}
