package ui

import (
	"fmt"
	"strings"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/txchen/litepaseo-desktop/internal/controller"
	lpruntime "github.com/txchen/litepaseo-desktop/internal/runtime"
)

// Run launches the native NSGo control window (GTK 4 on Linux, AppKit on macOS).
// It blocks until the user explicitly quits and managed services finish stopping.
func Run(ctrl *controller.Controller, version string, onReadyWindow func(showFn func())) {
	nsgo.Run(func(app *core.Scope) {
		desktop.SetShutdownMode(app, desktop.ShutdownOnExplicit)

		initSnap := ctrl.Snapshot()
		snapSig := core.NewSignal(app, &initSnap)
		showLogs := core.NewSignal(app, false)
		quitting := core.NewSignal(app, false)

		ctrl.Subscribe(func(s controller.Snapshot) {
			copySnap := s
			app.Post(func() {
				snapSig.Set(&copySnap)
			})
		})

		beginQuit := func() {
			if quitting.Get() {
				return
			}
			quitting.Set(true)
			go func() {
				ctrl.Shutdown()
				app.Post(func() {
					app.Quit()
				})
			}()
		}

		requestQuitWithBusyCheck := func(cx *core.Scope, q *desktop.QuitRequest) {
			if q != nil && q.Forced() {
				beginQuit()
				return
			}
			if quitting.Get() {
				return
			}
			var deferDone func(bool)
			if q != nil {
				deferDone = q.Defer()
			}

			go func() {
				busy, reason := ctrl.CheckBusyBeforeQuit()
				app.Post(func() {
					if !busy {
						if deferDone != nil {
							deferDone(false)
						}
						beginQuit()
						return
					}
					base.ShowAlertDialog(cx, base.AlertDialog{
						Title:       "Agents are still running",
						Description: fmt.Sprintf("Stopping LitePaseo Desktop will interrupt active Paseo agents (%s). Keep running instead?", reason),
						Actions: []core.AlertAction{
							{Label: "Keep Running", Role: core.AlertCancel},
							{Label: "Stop Anyway", Role: core.AlertDestructive},
						},
					}, func(choice string) {
						if deferDone != nil {
							deferDone(false)
						}
						if choice == "Stop Anyway" {
							beginQuit()
						}
					})
				})
			}()
		}

		desktop.OnQuitRequest(app, func(q *desktop.QuitRequest) {
			requestQuitWithBusyCheck(app, q)
		})

		showMain := func() {
			app.Post(func() {
				if w := desktop.MainWindow(app); w != nil {
					w.Show()
				}
			})
		}

		desktop.OnReopen(app, func() {
			showMain()
		})

		if onReadyWindow != nil {
			onReadyWindow(showMain)
		}

		// Optional tray icon (macOS menu bar / Linux StatusNotifierItem when available).
		// Main window always opens visibly on launch so GNOME users without tray extensions have full control.
		desktop.NewTray(app, desktop.TrayOptions{
			Tooltip: "LitePaseo Desktop",
			Menu: func() []desktop.MenuItem {
				return []desktop.MenuItem{
					{Label: "Show Control Window", OnSelect: showMain},
					{Label: "Open LitePaseo UI", OnSelect: func() { go ctrl.OpenUI(false) }},
					{Separator: true},
					{Label: "Check for Updates", OnSelect: func() { ctrl.CheckForUpdatesAsync() }},
					{Separator: true},
					{Label: "Quit & Stop Services", OnSelect: func() { requestQuitWithBusyCheck(app, nil) }},
				}
			},
		})

		nsgo.SetMainView(app, func(cx *core.Scope) core.Node {
			desktop.SetTitle(cx, "LitePaseo Desktop")

			// Intercept window close so clicking the window X cleanly triggers our quit / keep-running dialog.
			if win := desktop.CurrentWindow(cx); win != nil {
				win.OnClosing(cx, func(ev *desktop.WindowClosing) {
					ev.Cancel()
					requestQuitWithBusyCheck(cx, nil)
				})
			}

			return renderControlWindow(cx, ctrl, version, snapSig, showLogs, quitting, func() {
				requestQuitWithBusyCheck(cx, nil)
			})
		})

		ctrl.StartAsync()
	}, nsgo.WindowSize(500, 620), nsgo.InstanceKey("dev.litepaseo.desktop"))
}

func renderControlWindow(
	cx *core.Scope,
	ctrl *controller.Controller,
	version string,
	snapSig *core.Signal[*controller.Snapshot],
	showLogs *core.Signal[bool],
	quitting *core.Signal[bool],
	onQuit func(),
) core.Node {
	colors := ui.ColorsOf(cx)

	statusColor := func() core.Color {
		switch snapSig.Get().State {
		case controller.StateReady:
			return colors.Up()
		case controller.StateNeedsAttention:
			return colors.Danger()
		case controller.StateSwitching, controller.StateRecovering, controller.StateStopping:
			return colors.Warn()
		default:
			return colors.Accent()
		}
	}

	return core.Scroll{
		StyleFunc: func() core.Style {
			return core.Style{
				Width:      core.Pct(100),
				Height:     core.Pct(100),
				Background: colors.Background(),
				Color:      colors.Text(),
			}
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{
					Width:   core.Pct(100),
					Padding: core.All(18),
					Gap:     14,
				},
				Children: []core.Node{
					// Header
					core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{Gap: 2},
								Children: []core.Node{
									core.Text{
										Content: "LitePaseo Desktop",
										StyleFunc: func() core.Style {
											return ui.TypeHeading.Merge(core.Style{
												FontSize:   20,
												LineHeight: 24,
												Color:      colors.Text(),
											})
										},
									},
									core.Text{
										ContentFunc: func() string {
											s := snapSig.Get()
											if s.NodeVersion != "" {
												src := "system"
												if s.NodeManaged {
													src = "managed"
												}
												return fmt.Sprintf("v%s · Node v%s (%s)", version, s.NodeVersion, src)
											}
											return "v" + version
										},
										StyleFunc: func() core.Style {
											return ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})
										},
									},
								},
							},
							core.View{
								StyleFunc: func() core.Style {
									return core.Style{
										Padding:      core.Symmetric(5, 10),
										CornerRadius: 999,
										Background:   colors.Surface(),
										BorderWidth:  1,
										BorderColor:  statusColor(),
									}
								},
								Children: []core.Node{
									core.Text{
										ContentFunc: func() string { return string(snapSig.Get().State) },
										StyleFunc: func() core.Style {
											return ui.TypeCaption.Merge(core.Style{
												Color:      statusColor(),
												FontWeight: core.FontWeightSemibold,
											})
										},
									},
								},
							},
						},
					},

					// Status summary card
					core.View{
						StyleFunc: func() core.Style {
							return core.Style{
								Padding:      core.All(14),
								CornerRadius: 10,
								Background:   colors.Surface(),
								BorderWidth:  1,
								BorderColor:  colors.Border(),
								Gap:          8,
							}
						},
						Children: []core.Node{
							core.Text{
								ContentFunc: func() string { return snapSig.Get().StatusMessage },
								StyleFunc: func() core.Style {
									return core.Style{
										FontSize:   14,
										FontWeight: core.FontWeightMedium,
										Color:      colors.Text(),
									}
								},
							},
							core.Show{
								When: func() bool { return snapSig.Get().OpProgress.Active },
								Then: func(cx *core.Scope) core.Node {
									return renderProgressPanel(colors, func() controller.ProgressInfo {
										return snapSig.Get().OpProgress
									})
								},
							},
							core.Show{
								When: func() bool { return snapSig.Get().ErrorMessage != "" },
								Then: func(cx *core.Scope) core.Node {
									return core.Text{
										ContentFunc: func() string { return snapSig.Get().ErrorMessage },
										StyleFunc: func() core.Style {
											return ui.TypeCaption.Merge(core.Style{Color: colors.Danger()})
										},
									}
								},
							},
							core.View{
								Style: core.Style{Direction: core.Row, Gap: 8},
								Children: []core.Node{
									ui.Button{
										Text:    "Open UI",
										Variant: ui.ButtonPrimary,
										Flex:    1,
										Disabled: func() bool {
											return !snapSig.Get().CanOpenUI || quitting.Get()
										},
										OnPress: func() { go ctrl.OpenUI(false) },
									},
									ui.Button{
										Text:    "Default Browser",
										Variant: ui.ButtonSecondary,
										Disabled: func() bool {
											return !snapSig.Get().CanOpenUI || quitting.Get()
										},
										OnPress: func() { go ctrl.OpenUI(true) },
									},
									core.Show{
										When: func() bool { return snapSig.Get().State == controller.StateNeedsAttention },
										Then: func(cx *core.Scope) core.Node {
											return ui.Button{
												Text:    "Retry",
												Variant: ui.ButtonTinted,
												OnPress: func() { ctrl.RetryAsync() },
											}
										},
									},
								},
							},
						},
					},

					// Services card
					core.View{
						StyleFunc: func() core.Style {
							return core.Style{
								Padding:      core.All(14),
								CornerRadius: 10,
								Background:   colors.Surface(),
								BorderWidth:  1,
								BorderColor:  colors.Border(),
								Gap:          10,
							}
						},
						Children: []core.Node{
							core.Text{
								Content: "Local Services",
								StyleFunc: func() core.Style {
									return ui.TypeCaption.Merge(core.Style{
										Color:      colors.Muted(),
										FontWeight: core.FontWeightSemibold,
									})
								},
							},
							serviceRow(cx, colors, "Paseo Daemon", func() controller.ServiceInfo { return snapSig.Get().Paseo }),
							core.View{
								StyleFunc: func() core.Style {
									return core.Style{Height: core.Pt(1), Width: core.Pct(100), Background: colors.Line()}
								},
							},
							serviceRow(cx, colors, "LitePaseo Server", func() controller.ServiceInfo { return snapSig.Get().LitePaseo }),
						},
					},

					// Updates card
					core.View{
						StyleFunc: func() core.Style {
							return core.Style{
								Padding:      core.All(14),
								CornerRadius: 10,
								Background:   colors.Surface(),
								BorderWidth:  1,
								BorderColor:  colors.Border(),
								Gap:          8,
							}
						},
						Children: []core.Node{
							core.View{
								Style: core.Style{
									Direction:      core.Row,
									AlignItems:     core.AlignCenter,
									JustifyContent: core.JustifySpaceBetween,
								},
								Children: []core.Node{
									core.Text{
										Content: "Runtime Updates",
										StyleFunc: func() core.Style {
											return ui.TypeCaption.Merge(core.Style{
												Color:      colors.Muted(),
												FontWeight: core.FontWeightSemibold,
											})
										},
									},
									core.Text{
										ContentFunc: func() string { return string(snapSig.Get().UpdateStatus) },
										StyleFunc: func() core.Style {
											return ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})
										},
									},
								},
							},
							core.Show{
								When: func() bool { return snapSig.Get().UpdateDetail != "" },
								Then: func(cx *core.Scope) core.Node {
									return core.Text{
										ContentFunc: func() string { return snapSig.Get().UpdateDetail },
										StyleFunc: func() core.Style {
											return ui.TypeCaption.Merge(core.Style{Color: colors.Text()})
										},
									}
								},
							},
							core.Show{
								When: func() bool { return snapSig.Get().UpdateProgress.Active },
								Then: func(cx *core.Scope) core.Node {
									return renderProgressPanel(colors, func() controller.ProgressInfo {
										return snapSig.Get().UpdateProgress
									})
								},
							},
							core.View{
								Style: core.Style{Direction: core.Row, Gap: 8},
								Children: []core.Node{
									ui.Button{
										Text:    "Check for Updates",
										Variant: ui.ButtonOutline,
										Disabled: func() bool {
											return !snapSig.Get().CanCheck || quitting.Get()
										},
										OnPress: func() { ctrl.CheckForUpdatesAsync() },
									},
									core.Show{
										When: func() bool { return snapSig.Get().CanApply },
										Then: func(cx *core.Scope) core.Node {
											return ui.Button{
												Text:    "Apply Now",
												Variant: ui.ButtonTinted,
												OnPress: func() { ctrl.ApplyStagedUpdateAsync() },
											}
										},
									},
									core.Show{
										When: func() bool { return snapSig.Get().CanRollback },
										Then: func(cx *core.Scope) core.Node {
											return ui.Button{
												Text:    "Rollback",
												Variant: ui.ButtonGhost,
												OnPress: func() { ctrl.RollbackAsync() },
											}
										},
									},
								},
							},
						},
					},

					// Logs toggle & footer actions
					core.View{
						Style: core.Style{
							Direction:      core.Row,
							AlignItems:     core.AlignCenter,
							JustifyContent: core.JustifySpaceBetween,
							Gap:            8,
						},
						Children: []core.Node{
							ui.Button{
								TextFunc: func() string {
									if showLogs.Get() {
										return "Hide Logs"
									}
									return "Show Logs"
								},
								Variant: ui.ButtonGhost,
								OnPress: func() { showLogs.Set(!showLogs.Get()) },
							},
							ui.Button{
								TextFunc: func() string {
									if quitting.Get() {
										return "Stopping..."
									}
									return "Quit & Stop Services"
								},
								Variant: ui.ButtonDanger,
								Disabled: func() bool {
									return quitting.Get()
								},
								OnPress: onQuit,
							},
						},
					},

					// Collapsible sanitized event log
					core.Show{
						When: showLogs.Get,
						Then: func(cx *core.Scope) core.Node {
							return core.View{
								StyleFunc: func() core.Style {
									return core.Style{
										Padding:      core.All(12),
										CornerRadius: 8,
										Background:   colors.Inset(),
										BorderWidth:  1,
										BorderColor:  colors.Border(),
										Gap:          6,
									}
								},
								Children: []core.Node{
									core.Text{
										ContentFunc: func() string {
											s := snapSig.Get()
											return fmt.Sprintf("Events: %s\nLitePaseo: %s\nPaseo: %s",
												s.EventsLogPath, s.LitePaseoLogPath, s.PaseoLogPath)
										},
										StyleFunc: func() core.Style {
											return ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})
										},
									},
									core.Text{
										ContentFunc: func() string {
											lines := snapSig.Get().LogLines
											if len(lines) == 0 {
												return "(no events yet)"
											}
											start := 0
											if len(lines) > 25 {
												start = len(lines) - 25
											}
											return strings.Join(lines[start:], "\n")
										},
										StyleFunc: func() core.Style {
											return core.Style{
												FontSize:   11,
												LineHeight: 15,
												Color:      colors.Text(),
											}
										},
									},
								},
							}
						},
					},
				},
			},
		},
	}
}

func serviceRow(cx *core.Scope, colors ui.Colors, name string, get func() controller.ServiceInfo) core.Node {
	return core.View{
		Style: core.Style{
			Direction:      core.Row,
			AlignItems:     core.AlignCenter,
			JustifyContent: core.JustifySpaceBetween,
		},
		Children: []core.Node{
			core.View{
				Style: core.Style{Gap: 2},
				Children: []core.Node{
					core.Text{
						Content: name,
						StyleFunc: func() core.Style {
							return core.Style{FontSize: 13, FontWeight: core.FontWeightMedium, Color: colors.Text()}
						},
					},
					core.Text{
						ContentFunc: func() string {
							info := get()
							var parts []string
							if info.Version != "" {
								parts = append(parts, "v"+info.Version)
							}
							if info.Endpoint != "" {
								parts = append(parts, info.Endpoint)
							}
							if info.Detail != "" {
								parts = append(parts, info.Detail)
							}
							if len(parts) == 0 {
								return "Not started"
							}
							return strings.Join(parts, " · ")
						},
						StyleFunc: func() core.Style {
							return ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})
						},
					},
				},
			},
			core.Text{
				ContentFunc: func() string {
					info := get()
					if info.Healthy {
						return string(info.Ownership) + " · OK"
					}
					return string(info.Ownership)
				},
				StyleFunc: func() core.Style {
					info := get()
					c := colors.Muted()
					if info.Healthy {
						c = colors.Up()
					}
					return ui.TypeCaption.Merge(core.Style{Color: c, FontWeight: core.FontWeightSemibold})
				},
			},
		},
	}
}

func renderProgressPanel(colors ui.Colors, get func() controller.ProgressInfo) core.Node {
	return core.View{
		StyleFunc: func() core.Style {
			return core.Style{
				Padding:      core.All(10),
				CornerRadius: 8,
				Background:   colors.Inset(),
				BorderWidth:  1,
				BorderColor:  colors.Border(),
				Gap:          6,
			}
		},
		Children: []core.Node{
			// Step header + percentage / elapsed
			core.View{
				Style: core.Style{
					Direction:      core.Row,
					AlignItems:     core.AlignCenter,
					JustifyContent: core.JustifySpaceBetween,
					Gap:            8,
				},
				Children: []core.Node{
					core.View{
						Style: core.Style{
							Direction:  core.Row,
							AlignItems: core.AlignCenter,
							Gap:        6,
						},
						Children: []core.Node{
							ui.Spinner{
								Size:      13,
								LineWidth: 2,
							},
							core.Text{
								ContentFunc: func() string {
									p := get()
									if p.StepIndex > 0 && p.StepTotal > 0 {
										return fmt.Sprintf("Step %d/%d · %s", p.StepIndex, p.StepTotal, p.StepLabel)
									}
									if p.StepLabel != "" {
										return p.StepLabel
									}
									return "Working..."
								},
								StyleFunc: func() core.Style {
									return ui.TypeCaption.Merge(core.Style{
										Color:      colors.Text(),
										FontWeight: core.FontWeightSemibold,
									})
								},
							},
						},
					},
					core.Text{
						ContentFunc: func() string {
							p := get()
							var parts []string
							if !p.Indeterminate {
								pct := p.Percent
								if pct < 0 {
									pct = 0
								}
								if pct > 100 {
									pct = 100
								}
								parts = append(parts, fmt.Sprintf("%.0f%%", pct))
							}
							if p.Elapsed > 0 {
								parts = append(parts, lpruntime.FormatDuration(p.Elapsed))
							}
							return strings.Join(parts, " · ")
						},
						StyleFunc: func() core.Style {
							return ui.TypeCaption.Merge(core.Style{Color: colors.Muted()})
						},
					},
				},
			},
			// Progress bar
			ui.Progress{
				Value: func() float32 {
					return get().Percent
				},
				Indeterminate: func() bool {
					return get().Indeterminate
				},
				LabelFunc: func() string {
					return get().StepLabel
				},
				Style: core.Style{Width: core.Pct(100)},
			},
			// Live detail line (e.g. package count, downloaded/cached, active script)
			core.Show{
				When: func() bool { return get().Detail != "" },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: func() string { return get().Detail },
						StyleFunc: func() core.Style {
							return ui.TypeCaption.Merge(core.Style{Color: colors.Text()})
						},
					}
				},
			},
			// Completed steps trail
			core.Show{
				When: func() bool { return len(get().Completed) > 0 },
				Then: func(cx *core.Scope) core.Node {
					return core.Text{
						ContentFunc: func() string {
							done := get().Completed
							lines := make([]string, 0, len(done))
							for _, item := range done {
								lines = append(lines, "✓ "+item)
							}
							return strings.Join(lines, "\n")
						},
						StyleFunc: func() core.Style {
							return core.Style{
								FontSize:   11,
								LineHeight: 15,
								Color:      colors.Muted(),
							}
						},
					}
				},
			},
		},
	}
}
