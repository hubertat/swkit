package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit"
)

const reloadTestConfig = `{
	"Name": "t",
	"FakeDriver": {},
	"Lights": [{"Name": "Hall", "DigitalOutName": "mock_driver|d_out|1", "AutoOffSeconds": %s}]
}`

func writeConfig(t *testing.T, path, autoOff string) {
	t.Helper()
	data := strings.Replace(reloadTestConfig, "%s", autoOff, 1)
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

// AC2: an out-of-range hand edit is rejected by the preflight before the
// running instance is stopped: services keep running, the old instance is
// returned unchanged, and the log names the device.
func TestPerformReloadKeepsInstanceOnPreflightError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeConfig(t, path, "60")

	var logBuf bytes.Buffer
	logger := log.New(&logBuf)
	ctx := context.Background()

	current, err := loadSwKit(path, ctx, logger)
	if err != nil {
		t.Fatalf("loadSwKit: %v", err)
	}
	provider := swkit.NewStateProvider(current)
	configProvider := swkit.NewConfigProvider(current, path)

	stopped := false
	tickerDone := make(chan struct{})
	close(tickerDone)
	svcs := &appServices{serviceCancel: func() { stopped = true }, tickerDone: tickerDone}

	writeConfig(t, path, "86401")
	gotSk, gotSvcs := performReload(path, current, provider, configProvider, svcs, ctx, time.Second, 1, "test", logger)

	if gotSk != current || gotSvcs != svcs {
		t.Error("performReload replaced the running instance despite the invalid config")
	}
	if stopped {
		t.Error("performReload stopped the running services before validating the config")
	}
	// The logger quotes the error value, escaping its inner quotes.
	if !strings.Contains(logBuf.String(), `light \"Hall\": AutoOffSeconds 86401 out of range`) {
		t.Errorf("log does not name the device:\n%s", logBuf.String())
	}
	if !strings.Contains(logBuf.String(), "keeping current config") {
		t.Errorf("log does not say the current config is kept:\n%s", logBuf.String())
	}
}

func TestLoadSwKitRejectsInvalidAutoOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeConfig(t, path, "-1")
	_, err := loadSwKit(path, context.Background(), log.New(nil))
	if err == nil || !strings.Contains(err.Error(), `light "Hall": AutoOffSeconds -1 out of range`) {
		t.Fatalf("loadSwKit error = %v, want the preflight error", err)
	}
}
