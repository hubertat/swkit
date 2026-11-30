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

const autoOffServicesConfig = `{
	"Name": "t",
	"FakeDriver": {},
	"Lights": [{"Name": "Hall", "DigitalOutName": "mock_driver|d_out|1", "AutoOffSeconds": 600}],
	"Outlets": [{"Name": "Fan", "DigitalOutName": "mock_driver|d_out|2", "AutoOffSeconds": 600}]
}`

func loadAutoOffConfig(t *testing.T) *swkit.SwKit {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(autoOffServicesConfig), 0644); err != nil {
		t.Fatal(err)
	}
	sk, err := loadSwKit(path, context.Background(), log.New(nil))
	if err != nil {
		t.Fatalf("loadSwKit: %v", err)
	}
	return sk
}

// waitDeadline waits (real time, bounded) until the device has a deadline;
// the observer reads every 500 ms.
func waitDeadline(t *testing.T, sk *swkit.SwKit, name string) time.Time {
	t.Helper()
	limit := time.Now().Add(5 * time.Second)
	for {
		if at, ok := sk.AutoOffDeadline(name); ok {
			return at
		}
		if time.Now().After(limit) {
			t.Fatalf("no auto-off deadline for %s", name)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// AC2 (timers armed): a reload rejected by the preflight leaves the running
// instance's auto-off timers in place.
func TestAutoOffAC2_FailedReloadKeepsTimers(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeConfig(t, path, "60")
	logger := log.New(nil)
	current, err := loadSwKit(path, context.Background(), logger)
	if err != nil {
		t.Fatalf("loadSwKit: %v", err)
	}
	t.Cleanup(func() { _ = current.Close() })
	provider := swkit.NewStateProvider(current)
	configProvider := swkit.NewConfigProvider(current, path)
	if res := provider.SetDevice(0, true); res.Error != nil {
		t.Fatal(res.Error)
	}
	armed, ok := current.AutoOffDeadline("Hall")
	if !ok {
		t.Fatal("no deadline after switching on")
	}

	tickerDone := make(chan struct{})
	close(tickerDone)
	svcs := &appServices{serviceCancel: func() {}, tickerDone: tickerDone}
	writeConfig(t, path, "86401")
	gotSk, _ := performReload(path, current, provider, configProvider, svcs, context.Background(), time.Second, 1, "test", logger)
	if gotSk != current {
		t.Fatal("instance replaced")
	}
	if at, ok := current.AutoOffDeadline("Hall"); !ok || !at.Equal(armed) {
		t.Fatalf("deadline after the rejected reload = %v %v, want %v", at, ok, armed)
	}
}

// AC14: through startServices with no HomeKit PIN, a Light and an Outlet
// with HomeKit enabled and a forced sync on every tick: nothing panics, and
// an outside switch-on (here the raw output, like a wall switch) and a
// command each get a deadline.
func TestAutoOffAC14_StartServicesNoPin(t *testing.T) {
	sk := loadAutoOffConfig(t)
	svcs := startServices(context.Background(), sk, time.Millisecond, 1, "test", log.New(nil))
	defer func() {
		svcs.serviceCancel()
		<-svcs.tickerDone
		if err := sk.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	out, err := sk.FakeDriver.GetDigitalOutput("2")
	if err != nil {
		t.Fatal(err)
	}
	if err := out.Set(true); err != nil { // outside swkit's devices
		t.Fatal(err)
	}
	waitDeadline(t, sk, "Fan")

	provider := swkit.NewStateProvider(sk)
	if res := provider.ToggleDevice(0); res.Error != nil || !res.NewState {
		t.Fatalf("toggle = %+v", res)
	}
	if _, ok := sk.AutoOffDeadline("Hall"); !ok {
		t.Fatal("no deadline from the toggle")
	}
}

// AC14: through startServices with a PIN, auto-off enabled (observer
// running) and a forced sync on the first tick, with provider commands and
// state snapshots in parallel: nothing panics, -race is clean.
func TestAutoOffAC14_StartServicesWithPin(t *testing.T) {
	sk := loadAutoOffConfig(t)
	sk.HkPin = "12344321"
	sk.HkDirectory = t.TempDir()
	sk.HkAddress = "127.0.0.1:0"
	provider := swkit.NewStateProvider(sk)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 50; i++ {
			provider.ToggleDevice(i % 2)
		}
	}()
	// State snapshots (GetState reads isFaulty, which Sync writes) while the
	// sync ticker runs; bounded to the services' lifetime below.
	polled := make(chan struct{})
	go func() {
		defer close(polled)
		start := time.Now()
		for time.Since(start) < 25*time.Millisecond {
			_ = provider.GetState()
		}
	}()
	runServicesBriefly(t, sk)
	<-done
	<-polled
}
