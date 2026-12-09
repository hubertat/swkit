package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/log"
	"github.com/hubertat/servicemaker"
	"github.com/hubertat/swkit"
	"github.com/hubertat/swkit/agent"
	"github.com/hubertat/swkit/logging"
	"github.com/hubertat/swkit/server"
	"github.com/hubertat/swkit/ui/tui"
)

const defaultSyncInterval = "330ms"
const defaultSensorsSyncInterval = "10s"
const defaultForceSyncEveryCycle = 1000

var (
	Version string
	Build   string

	config              = flag.String("config", "config.json", "path of the configuration file")
	flagInstall         = flag.Bool("install", false, "Install service in os")
	syncInterval        = flag.String("sync", defaultSyncInterval, "sync interval (time.Duration)")
	forceSyncEveryCycle = flag.Int("force-sync-every", defaultForceSyncEveryCycle, "force sync every n cycles")
	sensorsSyncInterval = flag.String("sensors-sync", defaultSensorsSyncInterval, "sensors sync interval (time.Duration)")
	debug               = flag.Bool("debug", false, "debug mode")
	tuiEnabled          = flag.Bool("tui", false, "run TUI interface alongside server")

	swkService = servicemaker.ServiceMaker{
		User:               "swkit",
		UserGroups:         []string{"gpio"},
		ServicePath:        "/etc/systemd/system/swkit.service",
		ServiceDescription: "SwKit service: HomeKit enabled switch/input/roller shutter controller. github.com/hubertat/swkit",
		ExecDir:            "/srv/swkit",
		ExecName:           "swkit",
	}
)

// appServices holds the lifecycle handles for services tied to a SwKit instance.
type appServices struct {
	serviceCancel func()
	tickerDone    <-chan struct{}
	hkCancel      func()
	hkErrCh       <-chan error
}

// loadSwKit reads the config file, unmarshals it, runs the hardware-free
// Preflight and then Setup, with auto-off enabled (the daemon is the only
// program that runs auto-off timers, Q12).
func loadSwKit(configPath string, ctx context.Context, logger *log.Logger) (*swkit.SwKit, error) {
	sk, err := parseSwKit(configPath)
	if err != nil {
		return nil, err
	}
	return setupSwKit(sk, ctx, logger)
}

// setupSwKit is loadSwKit after parsing: Preflight, EnableAutoOff,
// EnableScheduler (no previous generation), Setup.
func setupSwKit(sk *swkit.SwKit, ctx context.Context, logger *log.Logger) (*swkit.SwKit, error) {
	if err := sk.Preflight(); err != nil {
		return nil, err
	}
	sk.EnableAutoOff()
	sk.EnableScheduler(swkit.ScheduleHandover{})
	if err := sk.Setup(ctx, logger); err != nil {
		return nil, err
	}
	return sk, nil
}

// parseSwKit reads and unmarshals the config file without running Setup.
func parseSwKit(configPath string) (*swkit.SwKit, error) {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, err
	}
	sk := &swkit.SwKit{}
	if err := json.Unmarshal(data, sk); err != nil {
		return nil, err
	}
	return sk, nil
}

// startHomeKit and runTicker are what startServices calls; tests wrap them to
// observe the order.
var (
	startHomeKit = (*swkit.SwKit).StartHomeKit
	runTicker    = (*swkit.SwKit).StartTicker
	// beforeProviderSwap runs in performReload after the new instance's
	// Setup succeeded and before the providers are swapped to it (tests
	// hold the reload there).
	beforeProviderSwap = func(*swkit.SwKit) {}
)

// startServices starts HomeKit (if configured), then the sync ticker and the
// scene scheduler for sk.
//
// The ticker starts only after StartHomeKit has returned: StartHomeKit runs
// every device's InitHk synchronously (also when it then fails to start the
// server), and a Sync running in the middle of an InitHk would see a
// half-initialised accessory. The scheduler is started next to the ticker,
// on the same context; it is running when startServices returns.
func startServices(parentCtx context.Context, sk *swkit.SwKit, syncDuration time.Duration, forceEvery int, version string, logger *log.Logger) *appServices {
	ctx, cancel := context.WithCancel(parentCtx)

	var hkCancel func()
	var hkErrCh <-chan error
	if len(sk.HkPin) == 8 {
		var err error
		hkCancel, hkErrCh, err = startHomeKit(sk, ctx, version)
		if err != nil {
			logger.Error("failed to start HomeKit", "err", err)
		} else {
			logger.Info("HomeKit started", "pin", sk.HkPin)
		}
	}

	done := make(chan struct{})
	go func() {
		runTicker(sk, ctx, syncDuration, forceEvery)
		close(done)
	}()

	sk.StartScheduler(ctx)

	return &appServices{
		serviceCancel: cancel,
		tickerDone:    done,
		hkCancel:      hkCancel,
		hkErrCh:       hkErrCh,
	}
}

// performReload loads the new config, stops old services, swaps the provider, and starts new services.
// Config is parsed and preflighted first for early validation; drivers (and MQTT) are only set up after old ones are torn down.
// On a config parse or preflight failure, the old sk and svcs are returned unchanged so the app keeps running.
func performReload(configPath string, currentSk *swkit.SwKit, provider *swkit.SwKitProvider, configProvider *swkit.SwKitConfigProvider,
	svcs *appServices, parentCtx context.Context, syncDuration time.Duration, forceEvery int, version string, logger *log.Logger) (*swkit.SwKit, *appServices) {

	// Parse config first for early validation — no drivers/MQTT yet.
	newSk, err := parseSwKit(configPath)
	if err != nil {
		logger.Error("reload failed (config parse error), keeping current config", "err", err)
		return currentSk, svcs
	}

	// Semantic checks that need no hardware (e.g. an out-of-range
	// AutoOffSeconds from a hand edit) run before anything is stopped, so an
	// invalid config keeps the running instance, and its timers, in place.
	if err := newSk.Preflight(); err != nil {
		logger.Error("reload failed (invalid config), keeping current config", "err", err)
		return currentSk, svcs
	}

	// Stop old services, the scene scheduler first; its clock state goes to
	// the new generation.
	handover := stopInstance(currentSk, svcs)

	// Close old drivers (including MQTT disconnect) before new ones connect.
	if closeErr := currentSk.Close(); closeErr != nil {
		logger.Error("error closing old SwKit drivers", "err", closeErr)
	}

	// Now set up new drivers and MQTT connections, with auto-off enabled
	// before Setup so it governs devices from the moment they exist.
	newSk.EnableAutoOff()
	newSk.EnableScheduler(handover)
	if err := newSk.Setup(parentCtx, logger); err != nil {
		logger.Error("reload failed (setup error), no active config — restart required", "err", err)
		return currentSk, svcs
	}

	// Swap the state provider and the config provider to point at the new
	// SwKit. Both must be swapped together - otherwise the config provider
	// keeps reading/writing through the old (now-closed) SwKit, and a save
	// triggered from the web UI (which itself causes a reload) would revert
	// any changes this reload just picked up.
	beforeProviderSwap(newSk)
	provider.Reload(newSk)
	configProvider.Swap(newSk)

	// Start services for the new SwKit.
	newSvcs := startServices(parentCtx, newSk, syncDuration, forceEvery, version, logger)
	logger.Info("config reloaded successfully")
	return newSk, newSvcs
}

// stopInstance stops the services of a running instance. The scene
// scheduler is stopped first, synchronously, so nothing is selected while
// the rest is torn down; then the services are cancelled and the sync ticker
// and the scheduler loop are waited for (the loop does no device I/O, so
// that wait is immediate). It returns the scheduler's clock state for the
// next generation. Reload and every shutdown path use it.
func stopInstance(sk *swkit.SwKit, svcs *appServices) swkit.ScheduleHandover {
	handover := sk.StopScheduler()
	svcs.serviceCancel()
	if svcs.hkCancel != nil {
		svcs.hkCancel()
	}
	<-svcs.tickerDone
	<-sk.SchedulerDone()
	return handover
}

func main() {
	flag.Parse()
	_ = sensorsSyncInterval // declared for future use
	logLevel := log.InfoLevel
	if *debug {
		logLevel = log.DebugLevel
	}
	logging.Init(logging.Config{
		Writer:            os.Stderr,
		Level:             logLevel,
		BroadcastRingSize: logging.DefaultRingSize,
	})
	loggerFactory := logging.NewFactory(nil)
	logger := loggerFactory.Logger(logging.PrefixMain)
	logger.Info("swkit started", "version", Version)

	if *debug {
		logger.Warn("debug mode enabled")
	}

	if *flagInstall {
		err := swkService.InstallService()
		if err != nil {
			panic(err)
		} else {
			logger.Info("service installed, will exit")
			return
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	syncDuration, err := time.ParseDuration(*syncInterval)
	if err != nil {
		panic(err)
	}

	sk, err := loadSwKit(*config, ctx, logger)
	if err != nil {
		logger.Fatal("failed to load config", "err", err)
	}
	logger.Debug("swkit setup done OK")

	sk.PrintIoStatus(os.Stdout)

	// Config provider holds the reload channel (also used by SSH/TUI).
	configProvider := swkit.NewConfigProvider(sk, *config)

	// State provider is swap-safe; updated on each reload.
	provider := swkit.NewStateProvider(sk)

	// Auto-load custom IO names if the file exists.
	if err := provider.LoadIoNames("io_names.json"); err == nil {
		logger.Info("loaded IO names from io_names.json", "count", len(provider.GetIoNames()))
	} else if !errors.Is(err, os.ErrNotExist) {
		logger.Warn("could not load io_names.json", "err", err)
	}

	// SIGHUP feeds into the config provider's reload channel.
	sighupCh := make(chan os.Signal, 1)
	signal.Notify(sighupCh, syscall.SIGHUP)
	go func() {
		for range sighupCh {
			logger.Info("SIGHUP received, triggering config reload")
			configProvider.TriggerReload()
		}
	}()

	// Initialize agent if API key is available.
	var ag *agent.Agent
	agentCfg := agent.DefaultConfig()
	if sk.Agent != nil {
		agentCfg = agentCfg.WithModel(sk.Agent.Model).WithSystemPrompt(sk.Agent.SystemPrompt)
	}
	if agentCfg.Valid() {
		var agentErr error
		ag, agentErr = agent.NewAgent(agentCfg, provider)
		if agentErr != nil {
			logger.Error("failed to create agent", "err", agentErr)
		} else {
			logger.Info("AI agent enabled", "model", agentCfg.Model)
		}
	} else {
		logger.Debug("AI agent disabled (ANTHROPIC_API_KEY not set)")
	}

	// Start SSH TUI server if configured.
	if sk.SshServer != nil && sk.SshServer.Enabled {
		sshOpts := server.SshServerOptions{
			BindAddress:        sk.SshServer.BindAddress,
			AuthorizedKeysPath: sk.SshServer.AuthorizedKeysPath,
			MaxSessions:        sk.SshServer.MaxSessions,
			IdleTimeoutSeconds: sk.SshServer.IdleTimeoutSeconds,
			MaxTimeoutSeconds:  sk.SshServer.MaxTimeoutSeconds,
		}
		sshSrv, err := server.NewSshTuiServerWithConfig(provider, configProvider, ag, logging.GetBroadcaster(),
			sk.SshServer.Port, sk.SshServer.HostKeyPath, sshOpts, logger)
		if err != nil {
			// The SSH server simply does not start. Notably this is also the
			// path taken when an explicitly configured AuthorizedKeysPath is
			// missing: refusing to serve is the safe outcome, and swkit keeps
			// driving the hardware without remote access.
			logger.Error("failed to create SSH server, SSH access disabled", "err", err)
		} else {
			go func() {
				if err := sshSrv.Start(ctx); err != nil {
					logger.Error("SSH server error", "err", err)
				}
			}()
		}
	}

	// Start Web UI server if configured.
	var webSrv *server.WebServer
	if sk.WebServer != nil && sk.WebServer.Enabled {
		getRawConfig := func() json.RawMessage {
			data, err := os.ReadFile(*config)
			if err != nil {
				return nil
			}
			return json.RawMessage(data)
		}
		services := server.ServicesConfig{
			WebPort: sk.WebServer.Port,
		}
		if sk.SshServer != nil && sk.SshServer.Enabled {
			services.SSHEnabled = true
			services.SSHPort = sk.SshServer.Port
		}
		if ag != nil {
			services.AgentEnabled = true
			services.AgentModel = agentCfg.Model
		}
		webSrv, err = server.NewWebServerWithConfig(provider, sk.WebServer.Port, logger, server.WebServerOptions{
			GetRawConfig:   getRawConfig,
			Version:        Version,
			Services:       services,
			Broadcaster:    logging.GetBroadcaster(),
			ConfigProvider: configProvider,
		})
		if err != nil {
			logger.Error("failed to create web server", "err", err)
			webSrv = nil
		} else {
			go func() {
				if err := webSrv.Start(ctx); err != nil {
					logger.Error("web server error", "err", err)
				}
			}()
		}
	}

	// Start Control UI server if configured.
	if sk.ControlServer != nil && sk.ControlServer.Enabled {
		endpoint := sk.ControlServer.Endpoint
		if endpoint == "" {
			endpoint = "/control"
		}
		cs, csErr := server.NewControlServer(provider, endpoint, sk.Name, logger)
		if csErr != nil {
			logger.Error("failed to create control server", "err", csErr)
		} else {
			sharePort := sk.ControlServer.Port == 0 ||
				(sk.WebServer != nil && sk.WebServer.Enabled && sk.ControlServer.Port == sk.WebServer.Port)
			controlPort := sk.ControlServer.Port
			if sharePort && webSrv != nil {
				cs.RegisterOn(webSrv.Mux())
				controlPort = webSrv.Port()
				logger.Info("control UI mounted on web server", "endpoint", endpoint)
			} else {
				go func() {
					if err := cs.StartOnPort(ctx, sk.ControlServer.Port); err != nil {
						logger.Error("control server error", "err", err)
					}
				}()
			}
			if sk.ControlServer.Advertise {
				go func() {
					if err := server.AdvertiseControl(ctx, sk.Name, controlPort, cs.Endpoint(), Version, logger); err != nil {
						logger.Error("control API mDNS advertisement failed", "err", err)
					}
				}()
			}
		}
	}

	// Start ticker and HomeKit.
	logger.Info("starting sync ticker", "interval", syncDuration)
	svcs := startServices(ctx, sk, syncDuration, *forceSyncEveryCycle, Version, logger)

	// Run TUI in a background goroutine if enabled.
	if *tuiEnabled {
		go func() {
			p := tea.NewProgram(tui.NewModelWithOptions(provider, configProvider, ag, nil, logging.GetBroadcaster()), tea.WithAltScreen())
			if _, err := p.Run(); err != nil {
				logger.Error("TUI error", "err", err)
			}
			logger.Info("TUI exited, shutting down...")
			cancel()
		}()
	}

	// Graceful shutdown signals.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)

	// Unified event loop: handles reload triggers, signals, HomeKit errors, and context cancellation.
	for {
		select {
		case <-configProvider.ReloadCh():
			sk, svcs = performReload(*config, sk, provider, configProvider, svcs, ctx, syncDuration, *forceSyncEveryCycle, Version, logger)

		case sig := <-sigCh:
			logger.Info("received signal, shutting down...", "signal", sig)
			signal.Stop(sigCh)
			signal.Stop(sighupCh)
			stopInstance(sk, svcs)
			if err := sk.Close(); err != nil {
				logger.Error("error during shutdown", "err", err)
			}
			cancel()
			logger.Info("swkit shutdown complete")
			return

		case err := <-svcs.hkErrCh:
			if err != nil {
				logger.Error("HomeKit terminated with error", "err", err)
			} else {
				logger.Info("HomeKit terminated ok")
			}
			stopInstance(sk, svcs)
			if err := sk.Close(); err != nil {
				logger.Error("error during shutdown", "err", err)
			}
			cancel()
			logger.Info("swkit shutdown complete")
			return

		case <-ctx.Done():
			// Context cancelled (e.g., TUI exited).
			stopInstance(sk, svcs)
			if err := sk.Close(); err != nil {
				logger.Error("error during shutdown", "err", err)
			}
			logger.Info("swkit shutdown complete")
			return
		}
	}
}
