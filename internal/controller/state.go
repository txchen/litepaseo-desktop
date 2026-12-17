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

// Snapshot is an immutable view of controller state rendered on the UI thread.
type Snapshot struct {
	State         AppState
	StatusMessage string
	ErrorMessage  string
	LocalURL      string
	TOTPRequired  bool

	NodeVersion string
	NodeManaged bool

	Paseo     ServiceInfo
	LitePaseo ServiceInfo

	UpdateStatus  UpdateStatus
	UpdateDetail  string
	StagedPair    *lpruntime.PairSpec
	CanApply      bool
	CanRollback   bool
	PreviousPair  *lpruntime.PairSpec
	CanOpenUI     bool
	CanCheck      bool
	BusyWarning   string
	LastCheckedAt time.Time

	LogLines          []string
	LitePaseoLogPath  string
	PaseoLogPath      string
	EventsLogPath     string
}
