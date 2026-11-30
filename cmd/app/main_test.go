package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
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

const servicesTestConfig = `{
	"Name": "t",
	"FakeDriver": {},
	"Lights": [{"Name": "Hall", "DigitalOutName": "mock_driver|d_out|1"}],
	"Outlets": [{"Name": "Fan", "DigitalOutName": "mock_driver|d_out|2"}],
	"DimmableLights": [{"Name": "Desk", "DigitalOutName": "mock_driver|d_out|3", "AnalogOutName": "mock_driver|a_out|4"}]
}`

// runServicesBriefly starts services with a forced sync on every tick, lets
// a few ticks run and stops them again.
func runServicesBriefly(t *testing.T, sk *swkit.SwKit) {
	t.Helper()
	svcs := startServices(context.Background(), sk, time.Millisecond, 1, "test", log.New(nil))
	time.Sleep(30 * time.Millisecond)
	svcs.serviceCancel()
	if svcs.hkCancel != nil {
		svcs.hkCancel()
	}
	<-svcs.tickerDone
	if svcs.hkErrCh != nil {
		select {
		case <-svcs.hkErrCh:
		case <-time.After(5 * time.Second):
			t.Error("HomeKit server did not stop")
		}
	}
	if err := sk.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// R2-F7, AC14 (partly): no HomeKit PIN, devices with HomeKit enabled, forced
// sync on every tick: nothing panics.
func TestStartServicesWithoutHomeKitPin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(servicesTestConfig), 0644); err != nil {
		t.Fatal(err)
	}
	sk, err := loadSwKit(path, context.Background(), log.New(nil))
	if err != nil {
		t.Fatalf("loadSwKit: %v", err)
	}
	runServicesBriefly(t, sk)
}

// R10-F1, AC14 (partly): with a PIN, the sync ticker starts only after
// StartHomeKit initialised every accessory, so a forced sync on the first
// tick never sees a half-built accessory. Run with -race.
//
// The order is asserted directly: StartHomeKit is wrapped so that, after
// every InitHk ran and before it returns, it waits for a ticker that was
// started too early to show up. A correct order never signals, so the test
// cannot pass by luck of scheduling; with the ticker started first, its
// goroutine signals well within the wait.
func TestStartServicesWithHomeKitPin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(servicesTestConfig), 0644); err != nil {
		t.Fatal(err)
	}
	sk, err := loadSwKit(path, context.Background(), log.New(nil))
	if err != nil {
		t.Fatalf("loadSwKit: %v", err)
	}
	sk.HkPin = "12344321"
	sk.HkDirectory = t.TempDir()
	sk.HkAddress = "127.0.0.1:0"

	origHK, origTicker := startHomeKit, runTicker
	t.Cleanup(func() { startHomeKit, runTicker = origHK, origTicker })
	tickerStarted := make(chan struct{})
	var once sync.Once
	var hkReturned, tickerEarly atomic.Bool
	runTicker = func(sk *swkit.SwKit, ctx context.Context, d time.Duration, n int) {
		once.Do(func() { close(tickerStarted) })
		origTicker(sk, ctx, d, n)
	}
	startHomeKit = func(sk *swkit.SwKit, ctx context.Context, v string) (func(), <-chan error, error) {
		c, ch, err := origHK(sk, ctx, v)
		select {
		case <-tickerStarted:
			tickerEarly.Store(true)
		case <-time.After(100 * time.Millisecond):
		}
		hkReturned.Store(true)
		return c, ch, err
	}

	runServicesBriefly(t, sk)
	if tickerEarly.Load() {
		t.Fatal("sync ticker started before StartHomeKit returned")
	}
	select {
	case <-tickerStarted:
	default:
		t.Fatal("sync ticker never started")
	}
	if !hkReturned.Load() {
		t.Fatal("StartHomeKit was not called")
	}
}
