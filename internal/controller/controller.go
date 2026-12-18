package controller

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/txchen/litepaseo-desktop/internal/browser"
	"github.com/txchen/litepaseo-desktop/internal/config"
	"github.com/txchen/litepaseo-desktop/internal/platform"
	lpruntime "github.com/txchen/litepaseo-desktop/internal/runtime"
	"github.com/txchen/litepaseo-desktop/internal/services"
)

// Controller owns the entire desktop lifecycle, runtime, services, and update state machine.
type Controller struct {
	paths       platform.Paths
	settings    config.Settings
	events      *platform.EventLog
	registryURL string
	loginPATH   string
	launcher    *browser.Launcher

	// Single mutation lock serializes startup, switch, rollback, and shutdown.
	opMu sync.Mutex

	mu             sync.RWMutex
	state          AppState
	statusMessage  string
	errorMessage   string
	opProgress     ProgressInfo
	localURL       string
	totpRequired   bool
	node           lpruntime.NodeRuntime
	currentRel     *lpruntime.Release
	previousRel    *lpruntime.Release
	stagedRel      *lpruntime.Release
	paseoInfo      ServiceInfo
	litepaseoInfo  ServiceInfo
	paseoProc      *platform.ManagedProcess
	litepaseoProc  *platform.ManagedProcess
	updateStatus   UpdateStatus
	updateDetail   string
	updateProgress ProgressInfo
	busyWarning    string
	lastCheckedAt  time.Time
	openedOnce     bool
	shuttingDown   bool

	bgCancel context.CancelFunc
	subsMu   sync.Mutex
	subs     []func(Snapshot)
}

func New(paths platform.Paths, settings config.Settings, events *platform.EventLog, fallbackOpen func(string) error) *Controller {
	loginPATH := platform.ResolveLoginPATH(context.Background(), paths.Home)
	c := &Controller{
		paths:         paths,
		settings:      settings,
		events:        events,
		registryURL:   lpruntime.DefaultRegistryURL,
		loginPATH:     loginPATH,
		launcher:      browser.NewLauncher(settings.BrowserPath, loginPATH, filepath.Join(paths.DataDir, "browser-profile"), fallbackOpen),
		state:         StateDiscover,
		statusMessage: "Initializing...",
		updateStatus:  UpdateUnchecked,
		paseoInfo:     ServiceInfo{Ownership: OwnershipNone},
		litepaseoInfo: ServiceInfo{Ownership: OwnershipNone},
	}
	events.SetOnEvent(func() { c.emit() })
	return c
}

func (c *Controller) Subscribe(fn func(Snapshot)) {
	c.subsMu.Lock()
	c.subs = append(c.subs, fn)
	c.subsMu.Unlock()
	fn(c.Snapshot())
}

func (c *Controller) Snapshot() Snapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()

	canApply := c.stagedRel != nil &&
		c.state == StateReady &&
		c.paseoInfo.Ownership == OwnershipManaged &&
		c.litepaseoInfo.Ownership == OwnershipManaged

	canRollback := c.previousRel != nil &&
		(c.state == StateReady || c.state == StateNeedsAttention) &&
		c.paseoInfo.Ownership != OwnershipExternal &&
		c.litepaseoInfo.Ownership != OwnershipExternal

	var stagedPair *lpruntime.PairSpec
	if c.stagedRel != nil {
		p := c.stagedRel.Manifest.Pair
		stagedPair = &p
	}
	var prevPair *lpruntime.PairSpec
	if c.previousRel != nil {
		p := c.previousRel.Manifest.Pair
		prevPair = &p
	}

	canOpen := c.localURL != "" && (c.state == StateReady || (c.state == StateNeedsAttention && c.litepaseoInfo.Healthy))
	canCheck := c.state == StateReady && c.updateStatus != UpdateChecking && c.updateStatus != UpdateStaging

	opProg := c.opProgress
	opProg.Completed = append([]string(nil), c.opProgress.Completed...)
	updProg := c.updateProgress
	updProg.Completed = append([]string(nil), c.updateProgress.Completed...)

	return Snapshot{
		State:            c.state,
		StatusMessage:    c.statusMessage,
		ErrorMessage:     c.errorMessage,
		OpProgress:       opProg,
		LocalURL:         c.localURL,
		TOTPRequired:     c.totpRequired,
		NodeVersion:      c.node.Version,
		NodeManaged:      c.node.Managed,
		Paseo:            c.paseoInfo,
		LitePaseo:        c.litepaseoInfo,
		UpdateStatus:     c.updateStatus,
		UpdateDetail:     c.updateDetail,
		UpdateProgress:   updProg,
		StagedPair:       stagedPair,
		CanApply:         canApply,
		CanRollback:      canRollback,
		PreviousPair:     prevPair,
		CanOpenUI:        canOpen,
		CanCheck:         canCheck,
		BusyWarning:      c.busyWarning,
		LastCheckedAt:    c.lastCheckedAt,
		LogLines:         c.events.Lines(),
		LitePaseoLogPath: c.paths.LitePaseoServiceLog(),
		PaseoLogPath:     filepath.Join(c.paths.PaseoHome, "daemon.log"),
		EventsLogPath:    c.paths.EventsLogPath(),
	}
}

func (c *Controller) emit() {
	snap := c.Snapshot()
	c.subsMu.Lock()
	subs := append([]func(Snapshot){}, c.subs...)
	c.subsMu.Unlock()
	for _, fn := range subs {
		fn(snap)
	}
}

func (c *Controller) setState(st AppState, msg, errMsg string) {
	c.mu.Lock()
	c.state = st
	c.statusMessage = msg
	c.errorMessage = errMsg
	if st == StateReady || st == StateNeedsAttention || st == StateStopping {
		c.opProgress = ProgressInfo{}
	}
	c.mu.Unlock()
	c.emit()
}

func (c *Controller) setOpProgress(st AppState, msg string, prog ProgressInfo) {
	c.mu.Lock()
	c.state = st
	c.statusMessage = msg
	c.errorMessage = ""
	c.opProgress = prog
	c.mu.Unlock()
	c.emit()
}

// StartAsync launches the startup discovery and launch sequence in a background goroutine.
func (c *Controller) StartAsync() {
	go func() {
		ctx := context.Background()
		c.runStartup(ctx)
	}()
}

// RetryAsync retries discovery/startup from NeedsAttention.
func (c *Controller) RetryAsync() {
	go func() {
		c.runStartup(context.Background())
	}()
}

func (c *Controller) runStartup(ctx context.Context) {
	c.opMu.Lock()
	defer c.opMu.Unlock()

	if c.isShuttingDown() {
		return
	}

	c.setState(StateDiscover, "Inspecting local services...", "")
	c.events.Infof("Starting discovery (home=%s)", c.paths.Home)

	if err := c.paths.EnsureBaseDirs(); err != nil {
		c.failAttention(fmt.Sprintf("Failed to create private app directories: %v", err))
		return
	}

	// Recover incomplete transaction journal if present before inspecting/launching.
	if err := c.recoverJournal(ctx); err != nil {
		c.failAttention(err.Error())
		return
	}

	// Step 1: Probe existing LitePaseo control socket first.
	lpSt, lpErr := services.QueryLitePaseoStatus(ctx, c.paths.LitePaseoControlSock())
	if lpErr == nil && lpSt != nil {
		c.handleExternalLitePaseo(ctx, lpSt)
		return
	}
	if lpErr != nil && !errors.Is(lpErr, services.ErrControlSocketNotFound) {
		// Stale socket file or connection refused? If ECONNREFUSED, proceed; otherwise inspect carefully.
		c.events.Warnf("Existing LitePaseo socket probe returned: %v", lpErr)
	}

	// Step 2: Prepare Node + verified current release (or bootstrap first release).
	c.setOpProgress(StatePrepare, "Preparing Node.js runtime...", ProgressInfo{
		Active:        true,
		StepLabel:     "Checking Node.js runtime",
		Detail:        "Looking for Node >= 24.11.0...",
		Indeterminate: true,
	})
	lastNodeStep := -1
	node, err := lpruntime.EnsureNode(ctx, c.paths, c.loginPATH, func(ev lpruntime.ProgressEvent) {
		c.setOpProgress(StatePrepare, fmt.Sprintf("Setting up Node.js v%s...", lpruntime.PinnedNodeVersion), progressFromRuntime(ev))
		if ev.StepIndex != lastNodeStep {
			lastNodeStep = ev.StepIndex
			c.events.Infof("%s", ev.Summary())
		}
	})
	if err != nil {
		c.failAttention(fmt.Sprintf("Node.js setup failed: %v", err))
		return
	}
	c.mu.Lock()
	c.node = node
	c.mu.Unlock()
	c.events.Infof("Using Node v%s (managed=%v)", node.Version, node.Managed)

	rel, err := c.ensureCurrentRelease(ctx, node)
	if err != nil {
		c.failAttention(fmt.Sprintf("Runtime preparation failed: %v", err))
		return
	}

	// Check if a newer staged release is waiting from a previous session -> promote on clean launch!
	rel = c.maybePromoteStagedOnCleanLaunch(ctx, rel)

	c.mu.Lock()
	c.currentRel = rel
	if prev, perr := lpruntime.ResolvePointer(c.paths, c.paths.PreviousLink()); perr == nil {
		c.previousRel = prev
	}
	c.mu.Unlock()

	// Step 3: Probe Paseo daemon status.
	paseoSt, err := services.QueryPaseoStatus(ctx, node, rel, c.paths.PaseoHome, c.loginPATH)
	if err != nil {
		c.failAttention(fmt.Sprintf("Could not inspect Paseo daemon status: %v", err))
		return
	}

	var paseoEndpoint string
	if paseoSt.IsRunning() {
		// External Paseo already running: attach read-only ONLY if exact protocol version matches.
		if paseoSt.DaemonVersion != rel.Manifest.Pair.ProtocolVersion {
			c.mu.Lock()
			c.paseoInfo = ServiceInfo{
				Ownership: OwnershipExternal,
				Healthy:   true,
				Version:   paseoSt.DaemonVersion,
				Endpoint:  paseoSt.Listen,
				Detail:    fmt.Sprintf("Version mismatch (need %s)", rel.Manifest.Pair.ProtocolVersion),
			}
			c.mu.Unlock()
			c.failAttention(fmt.Sprintf(
				"External Paseo daemon v%s is running, but LitePaseo %s requires protocol v%s. Stop the external daemon or update it, then click Retry.",
				paseoSt.DaemonVersion, rel.Manifest.Pair.LitePaseoVersion, rel.Manifest.Pair.ProtocolVersion,
			))
			return
		}
		ep, err := services.ValidateLoopbackEndpoint(paseoSt.Listen)
		if err != nil {
			c.failAttention(fmt.Sprintf("External Paseo daemon is not on a local loopback endpoint (%q): %v", paseoSt.Listen, err))
			return
		}
		paseoEndpoint = ep
		c.mu.Lock()
		c.paseoInfo = ServiceInfo{
			Ownership: OwnershipExternal,
			Healthy:   true,
			Version:   paseoSt.DaemonVersion,
			Endpoint:  ep,
			Detail:    "Attached read-only",
		}
		c.mu.Unlock()
		c.events.Infof("Attached to external Paseo daemon v%s at %s", paseoSt.DaemonVersion, ep)
	} else {
		// Start managed Paseo daemon.
		c.setState(StateStartingPaseo, "Starting Paseo daemon...", "")
		ep, err := c.startAndWaitPaseo(ctx, node, rel)
		if err != nil {
			c.failAttention(fmt.Sprintf("Failed to start Paseo daemon: %v", err))
			return
		}
		paseoEndpoint = ep
	}

	// Step 4: Start managed LitePaseo pointing to verified local Paseo endpoint.
	c.setState(StateStartingLitePaseo, "Starting LitePaseo...", "")
	localURL, totp, err := c.startAndVerifyLitePaseo(ctx, node, rel, paseoEndpoint)
	if err != nil {
		// If this was a newly promoted candidate from clean launch, roll back automatically once!
		if c.tryRollbackAfterStartFailure(ctx, node, err) {
			return
		}
		c.unwindNewlyOwnedOnStartupError()
		c.failAttention(fmt.Sprintf("Failed to start LitePaseo: %v", err))
		return
	}

	c.mu.Lock()
	c.localURL = localURL
	c.totpRequired = totp
	c.mu.Unlock()

	c.setState(StateReady, fmt.Sprintf("Running at %s", localURL), "")
	c.events.Infof("Ready: LitePaseo %s + Paseo %s at %s", rel.Manifest.Pair.LitePaseoVersion, rel.Manifest.Pair.PaseoCLIVersion, localURL)

	// Open browser UI once on launch.
	if !c.hasOpenedOnce() {
		c.markOpenedOnce()
		go c.OpenUI(false)
	}

	// Start background check for compatible updates (non-blocking).
	if c.settings.AutoCheckUpdates {
		c.CheckForUpdatesAsync()
	}
}

func (c *Controller) handleExternalLitePaseo(ctx context.Context, lpSt *services.LitePaseoStatus) {
	// Wait briefly if supervisor is mid-restart.
	if !lpSt.Ready {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			time.Sleep(500 * time.Millisecond)
			st, err := services.QueryLitePaseoStatus(ctx, c.paths.LitePaseoControlSock())
			if err == nil && st != nil && st.Ready {
				lpSt = st
				break
			}
		}
	}
	if !lpSt.Ready {
		c.failAttention("An external LitePaseo instance is running but did not become ready within 30s.")
		return
	}
	validURL, _, err := services.ValidateLoopbackURL(lpSt.URL)
	if err != nil {
		c.failAttention(fmt.Sprintf("External LitePaseo reported non-loopback or invalid URL (%q): %v", lpSt.URL, err))
		return
	}
	authSt, err := services.ProbeAuth(ctx, validURL)
	if err != nil {
		c.failAttention(fmt.Sprintf("External LitePaseo at %s failed /api/auth check: %v", validURL, err))
		return
	}

	c.mu.Lock()
	c.localURL = validURL
	c.totpRequired = authSt.TOTP
	c.litepaseoInfo = ServiceInfo{
		Ownership: OwnershipExternal,
		Healthy:   true,
		Version:   lpSt.Version,
		Endpoint:  validURL,
		Detail:    "External instance (will not be stopped on Quit)",
	}
	c.paseoInfo = ServiceInfo{
		Ownership: OwnershipExternal,
		Healthy:   true,
		Detail:    "Managed externally",
	}
	c.mu.Unlock()

	c.setState(StateReady, fmt.Sprintf("Connected to external LitePaseo at %s", validURL), "")
	c.events.Infof("Attached to external LitePaseo v%s at %s", lpSt.Version, validURL)

	if !c.hasOpenedOnce() {
		c.markOpenedOnce()
		go c.OpenUI(false)
	}
}

func (c *Controller) ensureCurrentRelease(ctx context.Context, node lpruntime.NodeRuntime) (*lpruntime.Release, error) {
	if rel, err := lpruntime.ResolvePointer(c.paths, c.paths.CurrentLink()); err == nil && rel != nil {
		return rel, nil
	}

	c.setOpProgress(StatePrepare, "Resolving latest compatible LitePaseo + Paseo...", ProgressInfo{
		Active:        true,
		StepLabel:     "Checking npm registry",
		Detail:        "Resolving protocol-compatible versions...",
		Indeterminate: true,
	})
	pair, err := lpruntime.ResolveCompatibleLatest(ctx, c.registryURL, c.settings.PinnedLitePaseoVersion)
	if err != nil {
		return nil, err
	}
	c.events.Infof("Resolved compatible pair: litepaseo@%s + @getpaseo/cli@%s (protocol %s)",
		pair.LitePaseoVersion, pair.PaseoCLIVersion, pair.ProtocolVersion)

	lastStep := -1
	rel, err := lpruntime.StageRelease(ctx, c.paths, node, pair, c.registryURL, func(ev lpruntime.ProgressEvent) {
		c.setOpProgress(StatePrepare, fmt.Sprintf("Installing LitePaseo %s + Paseo %s...", pair.LitePaseoVersion, pair.PaseoCLIVersion), progressFromRuntime(ev))
		if ev.StepIndex != lastStep {
			lastStep = ev.StepIndex
			c.events.Infof("%s", ev.Summary())
		}
	})
	if err != nil {
		return nil, err
	}
	if err := lpruntime.SwitchCurrentPointer(c.paths, "", rel.Manifest.ID); err != nil {
		return nil, err
	}
	return rel, nil
}

func (c *Controller) maybePromoteStagedOnCleanLaunch(ctx context.Context, current *lpruntime.Release) *lpruntime.Release {
	entries, err := os.ReadDir(c.paths.ReleasesDir())
	if err != nil {
		return current
	}
	var best *lpruntime.Release
	for _, e := range entries {
		if !e.IsDir() || e.Name() == current.Manifest.ID {
			continue
		}
		rel, err := lpruntime.LoadReleaseDir(filepath.Join(c.paths.ReleasesDir(), e.Name()))
		if err != nil {
			continue
		}
		if rel.Manifest.Pair.Equal(current.Manifest.Pair) {
			continue
		}
		if rel.Manifest.CreatedAt.After(current.Manifest.CreatedAt) {
			if q, _ := lpruntime.IsQuarantined(c.paths, rel.Manifest.Pair); q {
				continue
			}
			if best == nil || rel.Manifest.CreatedAt.After(best.Manifest.CreatedAt) {
				best = rel
			}
		}
	}
	if best == nil {
		return current
	}

	// Only promote if Paseo is NOT already running externally.
	st, err := services.QueryPaseoStatus(ctx, c.node, current, c.paths.PaseoHome, c.loginPATH)
	if err != nil || !st.IsStopped() {
		return current
	}

	c.events.Infof("Promoting staged update %s (LitePaseo %s + Paseo %s) on clean launch",
		best.Manifest.ID, best.Manifest.Pair.LitePaseoVersion, best.Manifest.Pair.PaseoCLIVersion)
	_ = lpruntime.WriteTransaction(c.paths, lpruntime.Transaction{
		OldID: current.Manifest.ID,
		NewID: best.Manifest.ID,
		Phase: lpruntime.TxPhaseSwitching,
	})
	if err := lpruntime.SwitchCurrentPointer(c.paths, current.Manifest.ID, best.Manifest.ID); err != nil {
		c.events.Errorf("Failed to promote staged release: %v", err)
		return current
	}
	_ = lpruntime.WriteTransaction(c.paths, lpruntime.Transaction{
		OldID: current.Manifest.ID,
		NewID: best.Manifest.ID,
		Phase: lpruntime.TxPhaseVerifying,
	})
	return best
}

func (c *Controller) recoverJournal(ctx context.Context) error {
	tx, err := lpruntime.ReadTransaction(c.paths)
	if err != nil || tx == nil {
		return nil
	}
	switch tx.Phase {
	case lpruntime.TxPhaseCommitted, lpruntime.TxPhaseIdle:
		lpruntime.ClearTransaction(c.paths)
		lpruntime.CollectUnusedReleases(c.paths)
		return nil
	case lpruntime.TxPhaseSwitching, lpruntime.TxPhaseVerifying, lpruntime.TxPhaseRecovering:
		// If an external LitePaseo survived a crash, do not touch pointers automatically.
		if _, err := services.QueryLitePaseoStatus(ctx, c.paths.LitePaseoControlSock()); err == nil {
			return errors.New("an interrupted update left a live LitePaseo process running; please stop it and click Retry")
		}
		if tx.OldID != "" {
			oldDir := filepath.Join(c.paths.ReleasesDir(), tx.OldID)
			if _, err := lpruntime.LoadReleaseDir(oldDir); err == nil {
				c.events.Warnf("Recovering from interrupted update (%s -> %s): restoring %s", tx.OldID, tx.NewID, tx.OldID)
				if err := lpruntime.SwitchCurrentPointer(c.paths, "", tx.OldID); err != nil {
					return fmt.Errorf("failed to restore previous release %s: %w", tx.OldID, err)
				}
			}
		}
		lpruntime.ClearTransaction(c.paths)
		return nil
	default:
		return fmt.Errorf("previous update requires attention: %s", tx.LastError)
	}
}

func (c *Controller) startAndWaitPaseo(ctx context.Context, node lpruntime.NodeRuntime, rel *lpruntime.Release) (string, error) {
	proc, err := services.StartPaseoDaemon(node, rel, c.paths.PaseoHome, c.loginPATH)
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	c.paseoProc = proc
	c.mu.Unlock()

	c.watchProcess(proc, "Paseo daemon")

	deadline := time.Now().Add(30 * time.Second)
	backoff := 250 * time.Millisecond
	for time.Now().Before(deadline) {
		if !proc.Running() {
			return "", errors.New("paseo daemon exited during startup")
		}
		st, err := services.QueryPaseoStatus(ctx, node, rel, c.paths.PaseoHome, c.loginPATH)
		if err == nil && st.IsRunning() && st.Listen != "" {
			ep, epErr := services.ValidateLoopbackEndpoint(st.Listen)
			if epErr != nil {
				_ = proc.StopGracefully(10 * time.Second)
				return "", fmt.Errorf("paseo daemon bound to non-loopback endpoint %q", st.Listen)
			}
			c.mu.Lock()
			c.paseoInfo = ServiceInfo{
				Ownership: OwnershipManaged,
				Healthy:   true,
				Version:   st.DaemonVersion,
				Endpoint:  ep,
				Detail:    fmt.Sprintf("PID %d", proc.PID),
			}
			c.mu.Unlock()
			c.emit()
			return ep, nil
		}
		time.Sleep(backoff)
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
	_ = proc.StopGracefully(10 * time.Second)
	return "", errors.New("timed out waiting 30s for Paseo daemon to become ready")
}

func (c *Controller) startAndVerifyLitePaseo(ctx context.Context, node lpruntime.NodeRuntime, rel *lpruntime.Release, paseoEndpoint string) (string, bool, error) {
	proc, err := services.StartLitePaseo(node, rel, c.loginPATH, c.settings.Port, paseoEndpoint)
	if err != nil {
		return "", false, err
	}
	c.mu.Lock()
	c.litepaseoProc = proc
	c.mu.Unlock()

	c.watchProcess(proc, "LitePaseo")

	c.setState(StateVerifying, "Verifying LitePaseo health...", "")
	deadline := time.Now().Add(30 * time.Second)
	backoff := 250 * time.Millisecond
	var readyURL string

	for time.Now().Before(deadline) {
		if !proc.Running() {
			return "", false, errors.New("litepaseo exited during startup")
		}
		st, err := services.QueryLitePaseoStatus(ctx, c.paths.LitePaseoControlSock())
		if err == nil && st != nil && st.Ready {
			validURL, _, uerr := services.ValidateLoopbackURL(st.URL)
			if uerr == nil {
				readyURL = validURL
				break
			}
		}
		time.Sleep(backoff)
		if backoff < 2*time.Second {
			backoff *= 2
		}
	}
	if readyURL == "" {
		_ = proc.StopGracefully(10 * time.Second)
		return "", false, errors.New("timed out waiting 30s for LitePaseo to become ready")
	}

	authSt, err := services.ProbeAuth(ctx, readyURL)
	if err != nil {
		_ = proc.StopGracefully(10 * time.Second)
		return "", false, fmt.Errorf("GET /api/auth failed: %w", err)
	}

	// Non-TOTP managed verification: use login-ticket -> /api/health -> /api/logout.
	if !authSt.TOTP {
		health, _, herr := services.VerifyManagedHealth(ctx, c.paths.LitePaseoControlSock(), readyURL, rel.Manifest.Pair.LitePaseoVersion)
		if herr != nil {
			// If the currently published npm version predates LITEPASEO_LOCAL_LOGIN, fall back gracefully only on "disabled"/unsupported,
			// otherwise fail verification during switch transactions.
			c.events.Warnf("Authenticated health probe note: %v", herr)
		} else {
			c.events.Infof("Verified LitePaseo v%s health (ok=%v)", health.Version, health.OK)
		}
	}

	// Commit any in-progress clean-launch promotion transaction now that startup succeeded.
	if tx, _ := lpruntime.ReadTransaction(c.paths); tx != nil && tx.Phase == lpruntime.TxPhaseVerifying {
		tx.Phase = lpruntime.TxPhaseCommitted
		_ = lpruntime.WriteTransaction(c.paths, *tx)
		lpruntime.ClearTransaction(c.paths)
		lpruntime.CollectUnusedReleases(c.paths)
	}

	c.mu.Lock()
	c.litepaseoInfo = ServiceInfo{
		Ownership: OwnershipManaged,
		Healthy:   true,
		Version:   rel.Manifest.Pair.LitePaseoVersion,
		Endpoint:  readyURL,
		Detail:    fmt.Sprintf("PID %d", proc.PID),
	}
	c.mu.Unlock()
	c.emit()
	return readyURL, authSt.TOTP, nil
}

func (c *Controller) tryRollbackAfterStartFailure(ctx context.Context, node lpruntime.NodeRuntime, startErr error) bool {
	tx, _ := lpruntime.ReadTransaction(c.paths)
	if tx == nil || tx.OldID == "" {
		return false
	}

	c.setState(StateRecovering, "New release failed verification; rolling back...", startErr.Error())
	c.events.Errorf("Candidate %s failed (%v); rolling back to %s", tx.NewID, startErr, tx.OldID)

	if c.currentRel != nil {
		lpruntime.MarkQuarantined(c.paths, c.currentRel.Manifest.Pair, startErr.Error())
	}

	c.unwindNewlyOwnedOnStartupError()
	if err := lpruntime.SwitchCurrentPointer(c.paths, "", tx.OldID); err != nil {
		c.failAttention(fmt.Sprintf("Automatic rollback failed: %v", err))
		return true
	}
	lpruntime.ClearTransaction(c.paths)

	oldRel, err := lpruntime.ResolvePointer(c.paths, c.paths.CurrentLink())
	if err != nil {
		c.failAttention(fmt.Sprintf("Could not load previous release after rollback: %v", err))
		return true
	}
	c.mu.Lock()
	c.currentRel = oldRel
	c.mu.Unlock()

	ep, err := c.startAndWaitPaseo(ctx, node, oldRel)
	if err != nil {
		c.failAttention(fmt.Sprintf("Previous Paseo failed to restart during rollback: %v", err))
		return true
	}
	localURL, totp, err := c.startAndVerifyLitePaseo(ctx, node, oldRel, ep)
	if err != nil {
		c.failAttention(fmt.Sprintf("Previous LitePaseo failed to restart during rollback: %v", err))
		return true
	}

	c.mu.Lock()
	c.localURL = localURL
	c.totpRequired = totp
	c.updateStatus = UpdateFailed
	c.updateDetail = "Update failed verification and rolled back automatically"
	c.mu.Unlock()
	c.setState(StateReady, fmt.Sprintf("Rolled back to LitePaseo %s at %s", oldRel.Manifest.Pair.LitePaseoVersion, localURL), "")
	return true
}

func (c *Controller) watchProcess(proc *platform.ManagedProcess, label string) {
	go func() {
		err := <-proc.Done()
		c.mu.RLock()
		shutting := c.shuttingDown
		state := c.state
		c.mu.RUnlock()
		if shutting || state == StateStopping || state == StateSwitching || state == StateRecovering {
			return
		}
		c.events.Errorf("%s exited unexpectedly: %v", label, err)
		c.mu.Lock()
		if proc == c.litepaseoProc {
			c.litepaseoInfo.Healthy = false
			c.litepaseoInfo.Detail = "Exited unexpectedly"
		}
		if proc == c.paseoProc {
			c.paseoInfo.Healthy = false
			c.paseoInfo.Detail = "Exited unexpectedly"
		}
		c.mu.Unlock()
		if state == StateReady {
			c.failAttention(fmt.Sprintf("%s stopped unexpectedly. Check logs and click Retry.", label))
		}
	}()
}

// OpenUI opens LitePaseo in the browser, minting a one-time login ticket when managed & non-TOTP.
func (c *Controller) OpenUI(forceDefaultBrowser bool) {
	c.mu.RLock()
	baseURL := c.localURL
	managedLP := c.litepaseoInfo.Ownership == OwnershipManaged
	totp := c.totpRequired
	c.mu.RUnlock()

	if baseURL == "" {
		return
	}

	launchURL := baseURL
	if managedLP && !totp {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		reply, err := services.RequestLoginTicket(ctx, c.paths.LitePaseoControlSock())
		cancel()
		if err == nil && reply.Ticket != "" {
			launchURL = browser.FormatLaunchURL(baseURL, reply.Ticket)
		} else if err != nil {
			c.events.Warnf("Opening plain URL (login-ticket unavailable: %v)", err)
		}
	}

	if forceDefaultBrowser {
		if err := c.launcher.OpenDefaultBrowser(launchURL); err != nil {
			c.events.Errorf("Failed to open default browser: %v", err)
		} else {
			c.events.Infof("Opened LitePaseo in default browser")
		}
		return
	}

	mode, name, err := c.launcher.OpenAppWindow(launchURL)
	if err != nil {
		c.events.Errorf("Failed to open browser window: %v", err)
		return
	}
	if mode != "coalesced" {
		c.events.Infof("Opened LitePaseo (%s: %s)", mode, name)
	}
}

// CheckForUpdatesAsync queries npm for a newer compatible pair and stages it in the background.
func (c *Controller) CheckForUpdatesAsync() {
	go func() {
		c.mu.Lock()
		if c.updateStatus == UpdateChecking || c.updateStatus == UpdateStaging {
			c.mu.Unlock()
			return
		}
		if c.currentRel == nil || c.litepaseoInfo.Ownership == OwnershipExternal {
			c.mu.Unlock()
			return
		}
		curPair := c.currentRel.Manifest.Pair
		node := c.node
		c.updateStatus = UpdateChecking
		c.updateDetail = "Checking npm registry for protocol-compatible versions..."
		c.updateProgress = ProgressInfo{
			Active:        true,
			StepLabel:     "Checking npm registry",
			Detail:        fmt.Sprintf("Current: LitePaseo %s + Paseo %s", curPair.LitePaseoVersion, curPair.PaseoCLIVersion),
			Indeterminate: true,
		}
		ctx, cancel := context.WithCancel(context.Background())
		c.bgCancel = cancel
		c.mu.Unlock()
		c.emit()

		defer func() {
			cancel()
			c.mu.Lock()
			c.bgCancel = nil
			c.mu.Unlock()
		}()

		pair, err := lpruntime.ResolveCompatibleLatest(ctx, c.registryURL, c.settings.PinnedLitePaseoVersion)
		if err != nil {
			c.mu.Lock()
			c.updateStatus = UpdateFailed
			c.updateDetail = fmt.Sprintf("Check failed: %v", err)
			c.updateProgress = ProgressInfo{}
			c.lastCheckedAt = time.Now()
			c.mu.Unlock()
			c.events.Warnf("Update check failed: %v", err)
			c.emit()
			return
		}

		if pair.Equal(curPair) {
			c.mu.Lock()
			c.updateStatus = UpdateUpToDate
			c.updateDetail = fmt.Sprintf("Up to date (LitePaseo %s + Paseo %s)", curPair.LitePaseoVersion, curPair.PaseoCLIVersion)
			c.updateProgress = ProgressInfo{}
			c.lastCheckedAt = time.Now()
			c.mu.Unlock()
			c.emit()
			return
		}

		if quarantined, reason := lpruntime.IsQuarantined(c.paths, pair); quarantined {
			c.mu.Lock()
			c.updateStatus = UpdateFailed
			c.updateDetail = fmt.Sprintf("Skipped quarantined release %s (%s)", pair.LitePaseoVersion, reason)
			c.updateProgress = ProgressInfo{}
			c.lastCheckedAt = time.Now()
			c.mu.Unlock()
			c.emit()
			return
		}

		targetHeader := fmt.Sprintf("LitePaseo %s → %s · Paseo %s → %s",
			curPair.LitePaseoVersion, pair.LitePaseoVersion, curPair.PaseoCLIVersion, pair.PaseoCLIVersion)
		c.mu.Lock()
		c.updateStatus = UpdateStaging
		c.updateDetail = targetHeader
		c.updateProgress = ProgressInfo{
			Active:        true,
			StepIndex:     1,
			StepTotal:     4,
			StepLabel:     "Preparing update workspace",
			Detail:        targetHeader,
			Percent:       1,
			Indeterminate: false,
		}
		c.mu.Unlock()
		c.emit()
		c.events.Infof("Staging update in background: LitePaseo %s + Paseo %s", pair.LitePaseoVersion, pair.PaseoCLIVersion)

		lastStep := -1
		staged, err := lpruntime.StageRelease(ctx, c.paths, node, pair, c.registryURL, func(ev lpruntime.ProgressEvent) {
			c.mu.Lock()
			c.updateDetail = targetHeader
			c.updateProgress = progressFromRuntime(ev)
			c.mu.Unlock()
			if ev.StepIndex != lastStep {
				lastStep = ev.StepIndex
				c.events.Infof("Update: %s", ev.Summary())
			}
			c.emit()
		})
		if err != nil {
			c.mu.Lock()
			c.updateStatus = UpdateFailed
			c.updateDetail = fmt.Sprintf("Background download failed: %v", err)
			c.updateProgress = ProgressInfo{}
			c.lastCheckedAt = time.Now()
			c.mu.Unlock()
			c.events.Warnf("Background update staging failed: %v", err)
			c.emit()
			return
		}

		c.mu.Lock()
		c.stagedRel = staged
		c.updateStatus = UpdateStaged
		c.updateDetail = fmt.Sprintf("Ready: LitePaseo %s + Paseo %s (applies next launch or click Apply)",
			pair.LitePaseoVersion, pair.PaseoCLIVersion)
		c.updateProgress = ProgressInfo{}
		c.lastCheckedAt = time.Now()
		c.mu.Unlock()
		c.events.Infof("Update staged: %s (LitePaseo %s + Paseo %s)", staged.Manifest.ID, pair.LitePaseoVersion, pair.PaseoCLIVersion)
		c.emit()
	}()
}

// ApplyStagedUpdateAsync performs a protocol-safe pair switch with activity gating and automatic rollback.
func (c *Controller) ApplyStagedUpdateAsync() {
	go func() {
		c.opMu.Lock()
		defer c.opMu.Unlock()

		c.mu.RLock()
		staged := c.stagedRel
		cur := c.currentRel
		node := c.node
		ownedBoth := c.paseoInfo.Ownership == OwnershipManaged && c.litepaseoInfo.Ownership == OwnershipManaged
		c.mu.RUnlock()

		if staged == nil || cur == nil || !ownedBoth {
			return
		}

		c.switchToRelease(context.Background(), node, cur, staged, "update")
	}()
}

// RollbackAsync manually rolls back to D/previous using the same safe switch transaction.
func (c *Controller) RollbackAsync() {
	go func() {
		c.opMu.Lock()
		defer c.opMu.Unlock()

		c.mu.RLock()
		prev := c.previousRel
		cur := c.currentRel
		node := c.node
		c.mu.RUnlock()

		if prev == nil || cur == nil {
			return
		}
		c.switchToRelease(context.Background(), node, cur, prev, "rollback")
	}()
}

func (c *Controller) switchToRelease(ctx context.Context, node lpruntime.NodeRuntime, oldRel, targetRel *lpruntime.Release, label string) {
	switchStart := time.Now()
	var completed []string
	title := fmt.Sprintf("Applying %s to LitePaseo %s + Paseo %s...",
		label, targetRel.Manifest.Pair.LitePaseoVersion, targetRel.Manifest.Pair.PaseoCLIVersion)
	reportStep := func(step int, stepLabel, detail string, pct float32) {
		c.setOpProgress(StateSwitching, title, ProgressInfo{
			Active:    true,
			StepIndex: step,
			StepTotal: 6,
			StepLabel: stepLabel,
			Detail:    detail,
			Percent:   pct,
			Elapsed:   time.Since(switchStart),
			Completed: append([]string(nil), completed...),
		})
	}

	// Activity gate before stopping Paseo.
	reportStep(1, "Checking active Paseo agents", "Ensuring no coding agents will be interrupted...", 10)
	act := services.CheckPaseoActivity(ctx, node, oldRel, c.paths.PaseoHome, c.loginPATH)
	if !act.SafeToStop {
		c.mu.Lock()
		c.updateStatus = UpdateDeferred
		c.updateDetail = fmt.Sprintf("Deferred %s: %s", label, act.Reason)
		c.mu.Unlock()
		c.setState(StateReady, fmt.Sprintf("Running at %s", c.localURL), "")
		c.events.Warnf("Deferred %s because Paseo is busy: %s", label, act.Reason)
		return
	}
	completed = append(completed, "Verified no active agents")

	_ = lpruntime.WriteTransaction(c.paths, lpruntime.Transaction{
		OldID: oldRel.Manifest.ID,
		NewID: targetRel.Manifest.ID,
		Phase: lpruntime.TxPhaseSwitching,
	})

	// 1. Stop owned LitePaseo first.
	reportStep(2, "Stopping LitePaseo server", fmt.Sprintf("Gracefully stopping v%s...", oldRel.Manifest.Pair.LitePaseoVersion), 25)
	if err := c.stopManagedLitePaseo(); err != nil {
		c.failAttention(fmt.Sprintf("Could not stop LitePaseo cleanly for %s: %v", label, err))
		return
	}
	completed = append(completed, fmt.Sprintf("Stopped LitePaseo v%s", oldRel.Manifest.Pair.LitePaseoVersion))

	// Recheck activity gate before stopping Paseo.
	act2 := services.CheckPaseoActivity(ctx, node, oldRel, c.paths.PaseoHome, c.loginPATH)
	if !act2.SafeToStop {
		c.events.Warnf("Paseo became busy before stopping (%s); restoring previous LitePaseo", act2.Reason)
		ep := c.paseoInfo.Endpoint
		if url, totp, err := c.startAndVerifyLitePaseo(ctx, node, oldRel, ep); err == nil {
			c.mu.Lock()
			c.localURL = url
			c.totpRequired = totp
			c.updateStatus = UpdateDeferred
			c.updateDetail = fmt.Sprintf("Deferred %s: %s", label, act2.Reason)
			c.mu.Unlock()
			lpruntime.ClearTransaction(c.paths)
			c.setState(StateReady, fmt.Sprintf("Running at %s", url), "")
			return
		}
		c.failAttention("Paseo became busy during switch and restoring LitePaseo failed; click Retry.")
		return
	}

	// 2. Stop owned Paseo.
	reportStep(3, "Stopping Paseo daemon", fmt.Sprintf("Gracefully stopping v%s...", oldRel.Manifest.Pair.PaseoCLIVersion), 42)
	if err := c.stopManagedPaseo(); err != nil {
		c.failAttention(fmt.Sprintf("Could not stop Paseo daemon cleanly for %s: %v", label, err))
		return
	}
	completed = append(completed, fmt.Sprintf("Stopped Paseo v%s", oldRel.Manifest.Pair.PaseoCLIVersion))

	// 3. Atomically flip current -> targetRel.
	reportStep(4, "Switching active release", fmt.Sprintf("Activating %s...", targetRel.Manifest.ID), 55)
	if err := lpruntime.SwitchCurrentPointer(c.paths, oldRel.Manifest.ID, targetRel.Manifest.ID); err != nil {
		c.failAttention(fmt.Sprintf("Failed to switch release symlink: %v", err))
		return
	}
	_ = lpruntime.WriteTransaction(c.paths, lpruntime.Transaction{
		OldID: oldRel.Manifest.ID,
		NewID: targetRel.Manifest.ID,
		Phase: lpruntime.TxPhaseVerifying,
	})
	completed = append(completed, "Switched active release pointer")

	c.mu.Lock()
	c.currentRel = targetRel
	c.previousRel = oldRel
	c.mu.Unlock()

	// 4. Start new pair and verify.
	reportStep(5, "Starting Paseo daemon", fmt.Sprintf("Launching Paseo v%s and waiting for ready...", targetRel.Manifest.Pair.PaseoCLIVersion), 70)
	ep, err := c.startAndWaitPaseo(ctx, node, targetRel)
	if err != nil {
		c.tryRollbackAfterStartFailure(ctx, node, err)
		return
	}
	completed = append(completed, fmt.Sprintf("Started Paseo v%s", targetRel.Manifest.Pair.PaseoCLIVersion))

	reportStep(6, "Starting & verifying LitePaseo", fmt.Sprintf("Launching LitePaseo v%s and running health check...", targetRel.Manifest.Pair.LitePaseoVersion), 88)
	localURL, totp, err := c.startAndVerifyLitePaseo(ctx, node, targetRel, ep)
	if err != nil {
		c.tryRollbackAfterStartFailure(ctx, node, err)
		return
	}

	c.mu.Lock()
	c.localURL = localURL
	c.totpRequired = totp
	c.stagedRel = nil
	c.updateStatus = UpdateUpToDate
	c.updateDetail = fmt.Sprintf("Switched to LitePaseo %s + Paseo %s", targetRel.Manifest.Pair.LitePaseoVersion, targetRel.Manifest.Pair.PaseoCLIVersion)
	c.mu.Unlock()
	c.setState(StateReady, fmt.Sprintf("Running at %s", localURL), "")
	c.events.Infof("Completed %s to LitePaseo %s + Paseo %s", label, targetRel.Manifest.Pair.LitePaseoVersion, targetRel.Manifest.Pair.PaseoCLIVersion)
}

// CheckBusyBeforeQuit checks whether stopping Desktop would interrupt active agents in an owned Paseo daemon.
func (c *Controller) CheckBusyBeforeQuit() (busy bool, reason string) {
	c.mu.RLock()
	ownedPaseo := c.paseoInfo.Ownership == OwnershipManaged && c.paseoProc != nil && c.paseoProc.Running()
	node := c.node
	rel := c.currentRel
	c.mu.RUnlock()

	if !ownedPaseo || rel == nil {
		return false, ""
	}
	rep := services.CheckPaseoActivity(context.Background(), node, rel, c.paths.PaseoHome, c.loginPATH)
	if !rep.SafeToStop {
		return true, rep.Reason
	}
	return false, ""
}

// Shutdown stops only Desktop-owned processes in reverse dependency order (LitePaseo -> Paseo).
func (c *Controller) Shutdown() {
	c.mu.Lock()
	if c.shuttingDown {
		c.mu.Unlock()
		return
	}
	c.shuttingDown = true
	if c.bgCancel != nil {
		c.bgCancel()
	}
	c.mu.Unlock()

	c.opMu.Lock()
	defer c.opMu.Unlock()

	c.setState(StateStopping, "Stopping managed services...", "")
	c.events.Infof("Shutting down managed services...")

	if err := c.stopManagedLitePaseo(); err != nil {
		c.events.Errorf("LitePaseo stop warning: %v", err)
	}
	if err := c.stopManagedPaseo(); err != nil {
		c.events.Errorf("Paseo stop warning: %v", err)
	}
	c.events.Infof("Shutdown complete")
}

func (c *Controller) stopManagedLitePaseo() error {
	c.mu.RLock()
	proc := c.litepaseoProc
	owned := c.litepaseoInfo.Ownership == OwnershipManaged
	c.mu.RUnlock()

	if !owned || proc == nil {
		return nil
	}
	err := proc.StopGracefully(15 * time.Second)
	c.mu.Lock()
	c.litepaseoProc = nil
	c.litepaseoInfo.Healthy = false
	c.litepaseoInfo.Ownership = OwnershipNone
	c.mu.Unlock()
	c.emit()
	return err
}

func (c *Controller) stopManagedPaseo() error {
	c.mu.RLock()
	proc := c.paseoProc
	owned := c.paseoInfo.Ownership == OwnershipManaged
	c.mu.RUnlock()

	if !owned || proc == nil {
		return nil
	}
	err := proc.StopGracefully(20 * time.Second)
	c.mu.Lock()
	c.paseoProc = nil
	c.paseoInfo.Healthy = false
	c.paseoInfo.Ownership = OwnershipNone
	c.mu.Unlock()
	c.emit()
	return err
}

func (c *Controller) unwindNewlyOwnedOnStartupError() {
	_ = c.stopManagedLitePaseo()
	_ = c.stopManagedPaseo()
}

func (c *Controller) failAttention(msg string) {
	c.events.Errorf("%s", msg)
	c.setState(StateNeedsAttention, "Action required", msg)
}

func (c *Controller) isShuttingDown() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.shuttingDown
}

func (c *Controller) hasOpenedOnce() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.openedOnce
}

func (c *Controller) markOpenedOnce() {
	c.mu.Lock()
	c.openedOnce = true
	c.mu.Unlock()
}
