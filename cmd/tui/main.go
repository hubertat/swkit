package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/charmbracelet/log"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hubertat/swkit"
	"github.com/hubertat/swkit/logging"
	"github.com/hubertat/swkit/ui/tui"
)

var (
	Version string
	Build   string

	config = flag.String("config", "config.json", "path of the configuration file")
	debug  = flag.Bool("debug", false, "debug mode")
)

func main() {
	flag.Parse()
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

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Load configuration
	sk, err := loadStandalone(*config, ctx, logger)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
	defer sk.Close()

	// Create state and config providers
	provider := swkit.NewStateProvider(sk)
	configProvider := swkit.NewConfigProvider(sk, *config)

	// Create and run TUI
	model := tui.NewModelWithOptions(provider, configProvider, nil, nil, logging.GetBroadcaster())
	p := tea.NewProgram(model, tea.WithAltScreen())

	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error running TUI: %v\n", err)
		os.Exit(1)
	}
}

// loadStandalone reads, preflights and sets up the config for the standalone
// TUI. It starts no HomeKit, no sync ticker and no scene scheduler: neither
// EnableAutoOff nor EnableScheduler is called, so a daemon running next to
// this program is the only one that enforces timers or fires schedules
// (Q16). The TUI shows schedules as forecasts, with the status "not running
// in this program".
func loadStandalone(path string, ctx context.Context, logger *log.Logger) (*swkit.SwKit, error) {
	configFile, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cannot open config file %s: %w", path, err)
	}
	defer configFile.Close()

	cBuff, err := io.ReadAll(configFile)
	if err != nil {
		return nil, fmt.Errorf("failed reading config file: %w", err)
	}

	sk := &swkit.SwKit{}
	if err := json.Unmarshal(cBuff, sk); err != nil {
		return nil, fmt.Errorf("failed parsing config JSON: %w", err)
	}

	if err := sk.Preflight(); err != nil {
		return nil, fmt.Errorf("invalid config: %w", err)
	}

	// Setup SwKit (but don't start HomeKit, the ticker or the scheduler)
	if err := sk.Setup(ctx, logger); err != nil {
		return nil, fmt.Errorf("failed to setup swkit: %w", err)
	}
	return sk, nil
}
