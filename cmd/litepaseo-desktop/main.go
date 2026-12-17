package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"sync"

	"github.com/txchen/litepaseo-desktop/internal/config"
	"github.com/txchen/litepaseo-desktop/internal/controller"
	"github.com/txchen/litepaseo-desktop/internal/distribution"
	"github.com/txchen/litepaseo-desktop/internal/platform"
	desktopui "github.com/txchen/litepaseo-desktop/internal/ui"
)

// Version is set at build time via -ldflags "-X main.Version=...".
var Version = "0.1.0-dev"

func main() {
	installFlag := flag.Bool("install", false, "Install LitePaseo Desktop into user space (no sudo)")
	uninstallFlag := flag.Bool("uninstall", false, "Uninstall LitePaseo Desktop from user space (preserves user data)")
	versionFlag := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *versionFlag {
		fmt.Printf("litepaseo-desktop %s\n", Version)
		return
	}

	paths, err := platform.ResolvePaths()
	if err != nil {
		fmt.Fprintf(os.Stderr, "litepaseo-desktop: %v\n", err)
		os.Exit(1)
	}

	if *installFlag {
		if err := distribution.InstallUserSpace(paths, "", Version); err != nil {
			fmt.Fprintf(os.Stderr, "install failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("LitePaseo Desktop installed in user space (no sudo used).")
		return
	}

	if *uninstallFlag {
		if err := distribution.UninstallUserSpace(paths); err != nil {
			fmt.Fprintf(os.Stderr, "uninstall failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Println("LitePaseo Desktop removed (user data in ~/.paseo and ~/.litepaseo preserved).")
		return
	}

	if err := paths.EnsureBaseDirs(); err != nil {
		fmt.Fprintf(os.Stderr, "litepaseo-desktop: %v\n", err)
		os.Exit(1)
	}

	// Single-instance lock: if already running, signal the running instance to show its control window.
	lock, err := platform.AcquireInstanceLock(paths.InstanceLockPath())
	if err != nil {
		if errors.Is(err, platform.ErrAlreadyRunning) {
			_ = platform.NotifyRunningInstance(paths.ActivateSocketPath())
			return
		}
		fmt.Fprintf(os.Stderr, "litepaseo-desktop: %v\n", err)
		os.Exit(1)
	}
	defer lock.Release()

	settings, err := config.Load(paths.SettingsPath())
	if err != nil {
		settings = config.Default()
	}
	events := platform.NewEventLog(paths.EventsLogPath())

	var showMu sync.Mutex
	var showWindow func()

	activateSrv, err := platform.StartActivateServer(paths.ActivateSocketPath(), func() {
		showMu.Lock()
		fn := showWindow
		showMu.Unlock()
		if fn != nil {
			fn()
		}
	})
	if err != nil {
		events.Warnf("Activation socket disabled: %v", err)
	} else {
		defer activateSrv.Close()
	}

	ctrl := controller.New(paths, settings, events, nil)
	desktopui.Run(ctrl, Version, func(fn func()) {
		showMu.Lock()
		showWindow = fn
		showMu.Unlock()
	})
}
