package controller

import (
	"time"

	lpruntime "github.com/txchen/litepaseo-desktop/internal/runtime"
)

type AppState string

const (
	StateDiscover          AppState = "Discovering"
	StatePrepare           AppState = "Preparing"
	StateStartingPaseo     AppState = "Starting Paseo"
	StateStartingLitePaseo AppState = "Starting LitePaseo"
	StateVerifying         AppState = "Verifying"
	StateReady             AppState = "Ready"
	StateSwitching         AppState = "Updating"
	StateRecovering        AppState = "Recovering"
	StateNeedsAttention    AppState = "Needs Attention"
	StateStopping          AppState = "Stopping"
)

type Ownership string

const (
	OwnershipNone     Ownership = "Stopped"
	OwnershipManaged  Ownership = "Managed"
	OwnershipExternal Ownership = "External"
)

type UpdateStatus string

const (
	UpdateUnchecked UpdateStatus = "Not checked"
	UpdateChecking  UpdateStatus = "Checking..."
	UpdateUpToDate  UpdateStatus = "Up to date"
	UpdateStaging   UpdateStatus = "Downloading update..."
	UpdateStaged    UpdateStatus = "Update ready"
	UpdateDeferred  UpdateStatus = "Deferred (agents running)"
	UpdateFailed    UpdateStatus = "Check failed"
)

type ServiceInfo struct {
	Ownership Ownership
	Healthy   bool
	Version   string
	Endpoint  string
	Detail    string
}

// ProgressInfo carries structured, real-time progress for long-running foreground
// setup/switch operations or background runtime staging.
type ProgressInfo struct {
	Active        bool
	StepIndex     int
	StepTotal     int
	StepLabel     string
	Detail        string
	Percent       float32
	Indeterminate bool
	Elapsed       time.Duration
	Completed     []string
}

func progressFromRuntime(ev lpruntime.ProgressEvent) ProgressInfo {
	return ProgressInfo{
		Active:        true,
		StepIndex:     ev.StepIndex,
		StepTotal:     ev.StepTotal,
		StepLabel:     ev.StepLabel,
		Detail:        ev.Detail,
		Percent:       ev.Percent,
		Indeterminate: ev.Indeterminate,
		Elapsed:       ev.Elapsed,
		Completed:     append([]string(nil), ev.Completed...),
	}
}

// Snapshot is an immutable view of controller state rendered on the UI thread.
type Snapshot struct {
	State         AppState
	StatusMessage string
	ErrorMessage  string
	OpProgress    ProgressInfo
	LocalURL      string
	TOTPRequired  bool

	NodeVersion string
	NodeManaged bool

	Paseo     ServiceInfo
	LitePaseo ServiceInfo

	UpdateStatus   UpdateStatus
	UpdateDetail   string
	UpdateProgress ProgressInfo
	StagedPair     *lpruntime.PairSpec
	CanApply       bool
	CanRollback    bool
	PreviousPair   *lpruntime.PairSpec
	CanOpenUI      bool
	CanCheck       bool
	BusyWarning    string
	LastCheckedAt  time.Time

	LogLines         []string
	LitePaseoLogPath string
	PaseoLogPath     string
	EventsLogPath    string
}
