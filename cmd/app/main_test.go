package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit"
	"github.com/hubertat/swkit/drivers"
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
		case err := <-svcs.hkErrCh:
			// A server stopped by its context ends with ErrServerClosed;
			// anything else means it failed to start or serve.
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				t.Errorf("HomeKit server: %v", err)
			}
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

// AC14: the daemon starts (setupSwKit, as loadSwKit does after parsing, then
// startServices) with the hardware already on: the device gets a full period
// from the first observation pass, with no command and no PIN.
func TestAutoOffAC14_DaemonStartsWithHardwareOn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(autoOffServicesConfig), 0644); err != nil {
		t.Fatal(err)
	}
	sk, err := parseSwKit(path)
	if err != nil {
		t.Fatal(err)
	}
	// Seed the hardware before the daemon starts: the mock driver serves
	// the first output registered under a name.
	if err := sk.FakeDriver.SetupIO(context.Background(), nil, []string{"1"}); err != nil {
		t.Fatal(err)
	}
	seeded, err := sk.FakeDriver.GetDigitalOutput("1")
	if err != nil {
		t.Fatal(err)
	}
	if err := seeded.Set(true); err != nil {
		t.Fatal(err)
	}
	before := time.Now()
	if _, err := setupSwKit(sk, context.Background(), log.New(nil)); err != nil {
		t.Fatalf("setupSwKit: %v", err)
	}
	svcs := startServices(context.Background(), sk, time.Millisecond, 1, "test", log.New(nil))
	defer func() {
		svcs.serviceCancel()
		<-svcs.tickerDone
		_ = sk.Close()
	}()
	at := waitDeadline(t, sk, "Hall")
	if d := at.Sub(before); d < 600*time.Second || d > 605*time.Second {
		t.Fatalf("deadline %v after start, want a full 600 s period", d)
	}
	if _, ok := sk.AutoOffDeadline("Fan"); ok {
		t.Fatal("the off outlet got a deadline")
	}
}

// AC14: a successful performReload enables the replacement. The reload is
// held at the provider swap: the new instance already runs timers (a command
// to it arms a deadline) while the provider still points at the closed old
// instance (its commands are refused); after the swap the provider reaches
// the new instance, whose command arms the deadline of the new period.
func TestAutoOffAC14_PerformReloadEnablesReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeConfig(t, path, "60")
	logger := log.New(nil)
	ctx := context.Background()
	current, err := loadSwKit(path, ctx, logger)
	if err != nil {
		t.Fatalf("loadSwKit: %v", err)
	}
	provider := swkit.NewStateProvider(current)
	configProvider := swkit.NewConfigProvider(current, path)
	svcs := startServices(ctx, current, time.Millisecond, 1, "test", logger)

	orig := beforeProviderSwap
	t.Cleanup(func() { beforeProviderSwap = orig })
	atSwap := make(chan *swkit.SwKit)
	release := make(chan struct{})
	beforeProviderSwap = func(newSk *swkit.SwKit) {
		atSwap <- newSk
		<-release
	}

	writeConfig(t, path, "30")
	type result struct {
		sk   *swkit.SwKit
		svcs *appServices
	}
	done := make(chan result, 1)
	go func() {
		sk, s := performReload(path, current, provider, configProvider, svcs, ctx, time.Millisecond, 1, "test", logger)
		done <- result{sk, s}
	}()
	var newSk *swkit.SwKit
	select {
	case newSk = <-atSwap:
	case <-time.After(5 * time.Second):
		t.Fatal("reload did not reach the provider swap")
	}
	// Held at the swap: the provider still resolves the old, closed instance.
	if res := provider.SetDevice(0, true); res.Error == nil {
		t.Errorf("command through the provider before the swap = %+v, want the closed refusal", res)
	}
	if !swkit.NewStateProvider(newSk).GetState().AutoOffRunning {
		t.Fatal("the replacement does not run auto-off timers")
	}
	if res := swkit.NewStateProvider(newSk).SetDevice(0, true); res.Error != nil {
		t.Fatalf("command to the replacement: %v", res.Error)
	}
	if _, ok := newSk.AutoOffDeadline("Hall"); !ok {
		t.Fatal("the replacement armed no deadline: auto-off not enabled before its Setup")
	}
	close(release)
	var got result
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("reload did not finish")
	}
	defer func() {
		got.svcs.serviceCancel()
		<-got.svcs.tickerDone
		_ = got.sk.Close()
	}()
	if got.sk != newSk {
		t.Fatal("performReload returned another instance")
	}
	if res := provider.SetDevice(0, false); res.Error != nil {
		t.Fatal(res.Error)
	}
	start := time.Now()
	if res := provider.SetDevice(0, true); res.Error != nil {
		t.Fatal(res.Error)
	}
	at, ok := newSk.AutoOffDeadline("Hall")
	if !ok {
		t.Fatal("no deadline after the swap")
	}
	if d := at.Sub(start); d < 29*time.Second || d > 31*time.Second {
		t.Fatalf("deadline in %v, want the new 30 s period", d)
	}
	if st := provider.GetState(); !st.AutoOffRunning || st.Devices[0].AutoOffSeconds != 30 {
		t.Fatalf("provider state after the swap = running %v, period %d", st.AutoOffRunning, st.Devices[0].AutoOffSeconds)
	}
}

// lagOutput makes the mock driver's output "1" of sk report each write only
// after lag (a driver that reports writes late, as Wago does until its next
// poll).
func lagOutput(t *testing.T, sk *swkit.SwKit, lag time.Duration) {
	t.Helper()
	out, err := sk.FakeDriver.GetDigitalOutput("1")
	if err != nil {
		t.Fatal(err)
	}
	out.(*drivers.MockOutput).SetReadLag(lag)
}

// AC14 end to end: with a lagging driver, a command through the provider at
// startup and the first command after a real performReload (held at its
// provider swap, then released) get their deadlines from the command,
// although the driver still reports the device off.
func TestAutoOffAC14_LaggingDriverThroughPerformReload(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeConfig(t, path, "60")
	logger := log.New(nil)
	ctx := context.Background()
	current, err := loadSwKit(path, ctx, logger)
	if err != nil {
		t.Fatalf("loadSwKit: %v", err)
	}
	lagOutput(t, current, time.Hour)
	provider := swkit.NewStateProvider(current)
	configProvider := swkit.NewConfigProvider(current, path)
	svcs := startServices(ctx, current, time.Millisecond, 1, "test", logger)

	checkDeadline := func(sk *swkit.SwKit, start time.Time, period time.Duration) {
		t.Helper()
		at, ok := sk.AutoOffDeadline("Hall")
		if !ok {
			t.Fatal("no deadline from the command")
		}
		if d := at.Sub(start); d < period-time.Second || d > period+time.Second {
			t.Fatalf("deadline in %v, want %v", d, period)
		}
		if st := provider.GetState(); st.Devices[0].IsOn {
			t.Fatal("the driver reports the write already; the test needs a lagging readback")
		}
	}
	start := time.Now()
	if res := provider.SetDevice(0, true); res.Error != nil || !res.NewState {
		t.Fatalf("set at startup = %+v", res)
	}
	checkDeadline(current, start, 60*time.Second)

	orig := beforeProviderSwap
	t.Cleanup(func() { beforeProviderSwap = orig })
	beforeProviderSwap = func(newSk *swkit.SwKit) { lagOutput(t, newSk, time.Hour) }
	writeConfig(t, path, "30")
	newSk, newSvcs := performReload(path, current, provider, configProvider, svcs, ctx, time.Millisecond, 1, "test", logger)
	if newSk == current {
		t.Fatal("reload failed")
	}
	defer func() {
		newSvcs.serviceCancel()
		<-newSvcs.tickerDone
		_ = newSk.Close()
	}()
	start = time.Now()
	if res := provider.SetDevice(0, true); res.Error != nil || !res.NewState {
		t.Fatalf("set after the swap = %+v", res)
	}
	checkDeadline(newSk, start, 30*time.Second)
	// Toggle decides from the trusted command, not the lagging reading: off.
	if res := provider.ToggleDevice(0); res.Error != nil {
		t.Fatal(res.Error)
	}
	if _, ok := newSk.AutoOffDeadline("Hall"); ok {
		t.Fatal("toggle after the on did not switch off (it acted on the lagging reading)")
	}
}
