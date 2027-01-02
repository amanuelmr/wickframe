// SPDX-License-Identifier: AGPL-3.0-only

// Command wickframe-desktop is the desktop app (FR-OPS-07, ADR-0009): the
// personal-mode server on a random loopback port, behind a gate that admits
// only its own window, and that window. The web UI uses the same HTTP and
// WebSocket API as in a browser, never Wails bindings.
//
// Closing the window keeps the server, and so alerts, running in the tray
// until Quit, or until `wickframe-desktop --quit` asks it to.
package main

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/amanuelmr/wickframe/internal/app"
	"github.com/amanuelmr/wickframe/internal/config"
	"github.com/amanuelmr/wickframe/internal/desktop"
	"github.com/amanuelmr/wickframe/internal/platform/clock"
	"github.com/amanuelmr/wickframe/internal/platform/logx"
	"github.com/amanuelmr/wickframe/internal/script/worker"
)

//go:embed icon.png
var icon []byte

var version = "dev"

func main() {
	// The app runs users' scripts in copies of this binary.
	if len(os.Args) == 3 && os.Args[1] == worker.Command {
		mib, _ := strconv.Atoi(os.Args[2])
		worker.Main(mib)
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "wickframe desktop:", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen on loopback: %w", err)
	}
	origin := "http://" + ln.Addr().String()
	// The origin is the only Host answered, which refuses DNS-rebound pages.
	c, _, err := config.Load("", os.Environ(), map[string]any{"mode": config.ModePersonal, "server.publicURL": origin})
	if err != nil {
		return err //nolint:wrapcheck // says which setting is wrong
	}
	var level slog.Level
	_ = level.UnmarshalText([]byte(c.Log.Level))
	log, err := logx.New(os.Stderr, logx.Format(c.Log.Format), level)
	if err != nil {
		return err //nolint:wrapcheck // already says what failed
	}

	var wails *application.App
	gate, handoff := desktop.NewGate(func(u string) { _ = wails.Browser.OpenURL(u) }, clock.System{}.Now)
	var window *application.WebviewWindow
	show := func() {
		if window.IsMinimised() {
			window.UnMinimise()
		}
		window.Show()
		window.Focus()
	}
	served := make(chan error, 1)
	wails = application.New(application.Options{
		Name:        "Wickframe",
		Description: "Charts, indicators and alerts on market data you connect yourself",
		Icon:        icon,
		// Two copies would share one SQLite file: a second launch shows the
		// first, or with --quit quits it.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "io.github.amanuelmr.wickframe",
			OnSecondInstanceLaunch: func(d application.SecondInstanceData) {
				if slices.Contains(d.Args, "--quit") {
					wails.Quit()
					return
				}
				show()
			},
		},
		// Wails exits the process once this returns.
		OnShutdown: func() {
			stop()
			select {
			case err := <-served:
				if err != nil && !errors.Is(err, context.Canceled) {
					log.Error("the server failed", "err", err)
					return
				}
				log.Info("stopped")
			case <-time.After(35 * time.Second): // Run's own budget is 30 s (NFR-REL-04)
				log.Error("the server did not stop in time")
			}
		},
	})
	window = wails.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:            "Wickframe",
		Width:            1440,
		Height:           900,
		MinWidth:         800,
		MinHeight:        560,
		URL:              origin + handoff,
		BackgroundColour: application.NewRGB(0x16, 0x18, 0x1b),
	})
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		e.Cancel()
		window.Hide()
	})
	wails.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { show() })

	menu := wails.NewMenu()
	menu.Add("Open Wickframe").OnClick(func(*application.Context) { show() })
	menu.AddSeparator()
	menu.Add("Quit").OnClick(func(*application.Context) { wails.Quit() })
	tray := wails.SystemTray.New().SetIcon(icon).SetMenu(menu).OnClick(show)
	tray.SetTooltip("Wickframe")

	go func() {
		served <- app.Run(ctx, ln, app.Options{Config: c, Version: version, Wrap: gate.Wrap}, log)
		// The window would point at nothing.
		if ctx.Err() == nil {
			wails.Quit()
		}
	}()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-signals
		wails.Quit()
	}()

	if err := wails.Run(); err != nil {
		return fmt.Errorf("desktop: %w", err)
	}
	return nil
}
