package swkit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/brutella/hap"
	"github.com/brutella/hap/accessory"
	"github.com/charmbracelet/log"
	drivers "github.com/hubertat/swkit/drivers"
)

// Regression tests for the CHG-001 core review (findings 1-12). Each one
// reproduces the reviewer's scenario, or the rule the decision asked for,
// with the fakes, the controller's fake clock and hooks.

// stopObserver stops the rig instance's observation readers after their
// first pass, so a test's read gate is taken only by the call under test.
func stopObserver(t *testing.T, r *aoRig, firstPassReads func() int) {
	t.Helper()
	waitReads(t, "first observation pass", 1, firstPassReads)
	c := r.sw.autoOff
	c.mu.Lock()
	stop := c.stopRead
	c.mu.Unlock()
	stop()
}

// ---- finding 1: an analog-only expiry makes no read before its off ----

// The reviewer's reproduction: an analog-only light at 60% with a 10 s
// period, and a driver read that blocks independently (the next read, by
// whoever makes it). The expiry still writes the minimum at 10 s, without
// reading, and later commands are not held behind it.
func TestAutoOffReview1_AnalogExpiryWritesOffDespiteBlockedRead(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
	}}, true)
	dl := r.device("A").(*DimmableLight)
	out := r.fd.Analog("1")
	stopObserver(t, r, out.Reads)
	dl.SetBrightness(60)
	r.wantDeadline("A", 10*sec)

	gate := out.BlockNextRead()
	defer gate.Release()
	reads := out.Reads()
	advanced := make(chan struct{})
	go func() { r.clk.Advance(10 * sec); close(advanced) }()
	select {
	case <-gate.Entered():
		t.Fatal("the expiry read the level before writing off")
	case <-advanced:
	}
	if out.Reads() != reads {
		t.Fatalf("expiry made %d reads", out.Reads()-reads)
	}
	if got, want := r.ahist("1"), "60@0s 0@10s"; got != want {
		t.Fatalf("history = %q, want %q", got, want)
	}
	r.wantDeadline("A", -1)
	// The level to restore was kept from the write: the next on writes 60.
	r.clk.Advance(sec)
	dl.SetValue(true) // inside the off's trust window: written, no read needed
	if got, want := r.ahist("1"), "60@0s 0@10s 60@11s"; got != want {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

// ---- HomeKit: a pre-existing race inside github.com/brutella/hap ----

// rigHkServer builds the HAP server for the rig's instance (every accessory
// initialised, as StartHomeKit does) on a memory store; it serves nothing.
func rigHkServer(t *testing.T, r *aoRig) {
	t.Helper()
	buildHkServer(t, r.sw)
}

// buildHkServer initialises every HomeKit accessory of sw and builds the HAP
// server on a memory store, as StartHomeKit does, without listening.
func buildHkServer(t *testing.T, sw *SwKit) *hap.Server {
	t.Helper()
	bridge := accessory.NewBridge(accessory.Info{Name: "test", Manufacturer: homeKitBridgeAuthor})
	var acc []*accessory.A
	for _, th := range sw.getHkThings() {
		if a := th.InitHk(); a != nil {
			a.Id = th.GetUniqueId()
			acc = append(acc, a)
		}
	}
	srv, err := hap.NewServer(hap.NewMemStore(), bridge.A, acc...)
	if err != nil {
		t.Fatalf("hap.NewServer: %v", err)
	}
	return srv
}

// remoteReq is a HomeKit controller's request, for SetValueRequest.
func remoteReq() *http.Request { return httptest.NewRequest("PUT", "/characteristics", nil) }

// hapRaceEnv enables TestHapRace_RemoteWriteVsExpiryCallback when it is
// exactly "1" (any other value, "0" included, skips it).
const hapRaceEnv = "SWKIT_HAP_RACE"

// Reproduction of a race inside github.com/brutella/hap v0.0.35 (see
// CLAUDE.md, Accepted Open Issues): its notification callback
// (notification.go, sendNotification) reads the characteristic's c.Val
// without the value lock, so a HomeKit remote write racing any local update
// of the same characteristic (driver state callback, forced Sync, and, with
// auto-off, an expiry reported through the state callback) is a data race.
// It exists on main and is not fixed upstream; swkit does not work around
// it. Skipped by default so `go test -race ./...` stays clean; run with
// SWKIT_HAP_RACE=1 go test -race -run TestHapRace . to check a dependency
// fix (it passes under -race once hap reads the value under its lock).
func TestHapRace_RemoteWriteVsExpiryCallback(t *testing.T) {
	if os.Getenv(hapRaceEnv) != "1" {
		t.Skip("known data race in github.com/brutella/hap v0.0.35 (notification.go reads c.Val without its lock); set " + hapRaceEnv + "=1 to run")
	}
	r := newAORig(t)
	r.fd.Digital("1").EnableStateCallback()
	r.setup(&SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 1}}}, true)
	rigHkServer(t, r)
	li := r.sw.lights[0]
	if !li.withCallback {
		t.Fatal("the light did not register its state callback")
	}

	const n = 500
	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			li.hk.Lightbulb.On.SetValueRequest(i%2 == 0, remoteReq())
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			r.clk.Advance(sec) // expiries: off through the driver callback
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			// The same output switched by another controller through the
			// driver (a Wago setter or Shelly status reports it back).
			_ = r.fd.Digital("1").Set(i%3 == 0)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < n; i++ {
			_ = li.Sync(true)
		}
	}()
	wg.Wait()
	// HomeKit ends matching the hardware once a sync ran.
	_ = li.Sync(true)
	if hw := r.fd.Digital("1").Hardware(); li.hk.Lightbulb.On.Value() != hw {
		t.Errorf("HomeKit On = %v, hardware %v", li.hk.Lightbulb.On.Value(), hw)
	}
}

// CHG-001 full review finding 2: HomeKit's own command order is kept. HAP
// stores a remote write before it dispatches the command (no swkit lock
// between the two), so an off and a sync that follow the command are the
// last publication: hardware and HomeKit both end off.
func TestHomeKitRemoteWriteStoredBeforeCommand(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}, true)
	rigHkServer(t, r)
	li := r.sw.lights[0]
	out := r.fd.Digital("1")

	gate := out.BlockNextWrite()
	defer gate.Release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		li.hk.Lightbulb.On.SetValueRequest(true, remoteReq())
	}()
	recv(t, "remote on reaching the driver", gate.Entered())
	if !li.hk.Lightbulb.On.Value() {
		t.Fatal("HomeKit did not store the remote on before dispatching the command")
	}
	gate.Release()
	recv(t, "remote write returning", done)

	li.SetValue(false)
	if err := li.Sync(true); err != nil {
		t.Fatal(err)
	}
	if out.Hardware() || li.hk.Lightbulb.On.Value() {
		t.Fatalf("hardware %v, HomeKit On %v; want both off", out.Hardware(), li.hk.Lightbulb.On.Value())
	}
}

// AC4: a remote characteristic write on an enabled accessory (HomeKit's own
// callback path, after the server was built) is a command: it switches the
// output and arms the deadline; a write of the value HomeKit already holds
// does not reach swkit (Q18).
func TestAutoOffAC4_HomeKitRemoteWrite(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{
		Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
		DimmableLights: []DimmableLightConfig{
			{Name: "D", DigitalOutName: "fake|d_out|2", AnalogOutName: "fake|a_out|3", AutoOffSeconds: 10},
		},
	}, true)
	rigHkServer(t, r)
	li := r.sw.lights[0]
	dl := r.sw.dimmableLights[0]

	if _, code := li.hk.Lightbulb.On.SetValueRequest(true, remoteReq()); code != 0 {
		t.Fatalf("remote write status %d", code)
	}
	r.wantDeadline("L", 10*sec)
	r.clk.Advance(4 * sec)
	li.hk.Lightbulb.On.SetValueRequest(true, remoteReq()) // same value: dropped (Q18)
	r.wantDeadline("L", 10*sec)

	dl.hk.Lightbulb.On.SetValueRequest(true, remoteReq())
	r.wantDeadline("D", 14*sec)
	r.clk.Advance(sec)
	dl.brightness.SetValueRequest(40, remoteReq()) // brightness: touch
	r.wantDeadline("D", 15*sec)
	if got := r.ahist("3"); got != "40@5s" {
		t.Errorf("brightness history = %q", got)
	}
	r.clk.Advance(10 * sec)
	if got := r.dhist("1"); got != "on@0s off@10s" {
		t.Errorf("light history = %q", got)
	}
	if got := r.dhist("2"); got != "on@4s off@15s" {
		t.Errorf("dimmer power history = %q", got)
	}
}

// ---- finding 3: one entry-scoped pending level for managed analog lights ----

// The reviewer's reproduction: an analog-only light set to 60%, read back
// at 60% (GetBrightness), switched off at the wall, then switched on within
// 3 s: the confirmed pending level no longer swallows the on, which writes
// the remembered 60.
func TestAutoOffReview3_ConfirmedLevelDoesNotSuppressOn(t *testing.T) {
	for _, readback := range []string{"GetBrightness", "Sync", "observer"} {
		t.Run(readback, func(t *testing.T) {
			r := newAORig(t)
			r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
				{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
			}}, true)
			dl := r.device("A").(*DimmableLight)
			out := r.fd.Analog("1")
			dl.SetBrightness(60)
			switch readback {
			case "GetBrightness":
				if pct, err := dl.GetBrightness(); err != nil || pct != 60 {
					t.Fatalf("GetBrightness = %d, %v", pct, err)
				}
			case "Sync":
				dl.InitHk()
				if err := dl.Sync(true); err != nil {
					t.Fatal(err)
				}
			case "observer":
				r.sw.autoOff.observe(t.Context(), r.sw.autoOff.byMember[dl])
			}
			out.SetHardware(0) // wall switch off
			r.clk.Advance(sec)
			dl.SetValue(true)
			if got, want := r.ahist("1"), "60@0s 60@1s"; got != want {
				t.Fatalf("history = %q, want %q (the on must be written)", got, want)
			}
			r.wantDeadline("A", 11*sec)
		})
	}
}

// CHG-001 full review finding 3: the state provider's raw read of a managed
// analog-only light confirms the entry's pending level (it reported the
// level to API clients as confirmed), so an on after a wall switch-off
// within 3 s is written with the remembered level. The observer is stopped,
// so only the provider read can confirm.
func TestAutoOffFullReview3_ProviderReadConfirmsPending(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
	}}, true)
	dl := r.device("A").(*DimmableLight)
	out := r.fd.Analog("1")
	stopObserver(t, r, out.Reads)
	p := NewStateProvider(r.sw)

	dl.SetBrightness(60)
	ds := p.GetState().Devices[0]
	if !ds.IsOn || ds.Brightness != 60 {
		t.Fatalf("provider state = on %v brightness %d, want on at 60", ds.IsOn, ds.Brightness)
	}
	out.SetHardware(0) // wall switch off
	r.clk.Advance(sec)
	dl.SetValue(true)
	if got, want := r.ahist("1"), "60@0s 60@1s"; got != want {
		t.Fatalf("history = %q, want %q (the on must be written)", got, want)
	}
	r.wantDeadline("A", 11*sec)

	// A level set at the dimmer itself and seen only by a provider poll is
	// remembered as the level to restore.
	r.clk.Advance(5 * sec)
	out.SetHardware(80)
	if ds := p.GetState().Devices[0]; ds.Brightness != 80 {
		t.Fatalf("provider brightness = %d, want 80", ds.Brightness)
	}
	out.SetHardware(0)
	r.clk.Advance(sec)
	dl.SetValue(true)
	if got, want := r.ahist("1"), "60@0s 60@1s 80@7s"; got != want {
		t.Fatalf("history = %q, want %q (restore the level the poll saw)", got, want)
	}
}

// The provider still reports the raw level: with genuine driver lag the
// written level is not reported (not confirmed) to API clients, and the
// pending level is kept, so an on within 3 s writes nothing.
func TestAutoOffFullReview3_ProviderReadKeepsLagUnconfirmed(t *testing.T) {
	r := newAORig(t)
	r.fd.Analog("1").SetLag(time.Minute)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
	}}, true)
	dl := r.device("A").(*DimmableLight)
	out := r.fd.Analog("1")
	stopObserver(t, r, out.Reads)
	p := NewStateProvider(r.sw)

	dl.SetBrightness(60)
	ds := p.GetState().Devices[0]
	if ds.IsOn || ds.Brightness != 0 {
		t.Fatalf("provider state = on %v brightness %d, want the raw off reading", ds.IsOn, ds.Brightness)
	}
	r.clk.Advance(sec)
	dl.SetValue(true) // still pending: no-op on
	if got, want := r.ahist("1"), "60@0s"; got != want {
		t.Fatalf("history = %q, want %q", got, want)
	}
}

// Separate pending records let another member's off leave a stale optimistic
// level on this device: with the entry's pending level, a reading through
// either member after B's off reports off.
func TestAutoOffReview3_OtherMembersOffSharesPending(t *testing.T) {
	r := newAORig(t)
	r.fd.Analog("1").SetLag(time.Minute) // the driver keeps reporting the initial 0
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
		{Name: "B", AnalogOutName: "fake|a_out|1"},
	}}, true)
	a := r.device("A").(*DimmableLight)
	b := r.device("B").(*DimmableLight)
	a.SetBrightness(60)
	b.SetValue(false)
	if on, err := a.GetState(); err != nil || on {
		t.Fatalf("A reads on=%v err=%v after B's off, want off", on, err)
	}
}

// Generation check: a read that started before a newer write and returns a
// value equal to that write's level does not confirm it. Lag 2 s: 40 is
// written at 0, a read held from 0.1 s samples the old 0, the off (0) is
// written at 1 s, the held read returns 0. At 2.5 s the driver still
// reports the intermediate 40; the off is still pending, so the light reads
// off and an on is written.
func TestAutoOffReview3_OlderReadCannotConfirmNewerWrite(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	m.out.SetLag(2 * sec)
	h.setEntries(aspec(m, time.Minute))
	e := h.entry(m)

	if _, err := h.c.setLevelPct(m, 40); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(100 * time.Millisecond)
	gate := m.out.BlockNextRead()
	got := make(chan int, 1)
	go func() {
		v, _ := h.c.readEntryLevel(e, m)
		got <- v
	}()
	recv(t, "held read", gate.Entered()) // sampled 0
	h.clk.Advance(900 * time.Millisecond)
	if _, err := h.c.setPower(m, false); err != nil {
		t.Fatal(err)
	}
	gate.Release()
	if v := recv(t, "held read result", got); v != 0 {
		t.Fatalf("held read = %d, want the pending 0", v)
	}
	h.clk.Advance(1500 * time.Millisecond)
	if v, err := h.c.readEntryLevel(e, m); err != nil || v != 0 {
		t.Fatalf("read at 2.5 s = %d, %v; want the pending off (0), not the stale 40", v, err)
	}
	m.SetValue(true)
	if got, want := h.ahist(m), "40@0s 0@1s 40@2.5s"; got != want {
		t.Fatalf("writes = %q, want %q", got, want)
	}
}

// Unmanaged analog-only lights keep their own pending level (auto-off not
// enabled): a write is reported until read back.
func TestAutoOffReview3_UnmanagedKeepsDevicePending(t *testing.T) {
	r := newAORig(t)
	r.fd.Analog("1").SetLag(time.Minute)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
	}}, false)
	dl := r.device("A").(*DimmableLight)
	dl.now = r.clk.Now
	dl.SetBrightness(60)
	if pct, err := dl.GetBrightness(); err != nil || pct != 60 {
		t.Fatalf("GetBrightness = %d, %v; want the pending 60", pct, err)
	}
	if !dl.pending.active {
		t.Fatal("device pending level not used without auto-off")
	}
}

// ---- finding 5: separate brightness and colour writes are admitted ----

// The reviewer's reproduction: an absolute brightness command through the
// provider to a managed dimmer with a separate power output, after the
// controller closed, writes nothing; so do the relative command (no read
// either) and a colour callback.
func TestAutoOffReview5_SecondaryWritesRefusedWhenClosed(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{
		DimmableLights: []DimmableLightConfig{
			{Name: "D", DigitalOutName: "fake|d_out|1", AnalogOutName: "fake|a_out|2", AutoOffSeconds: 10},
		},
		ColorLights: []ColorLightConfig{
			{Name: "C", DigitalOutName: "fake|d_out|3", RgbwOutName: "fake|rgbw_out|4", AutoOffSeconds: 10},
		},
	}, true)
	p := NewStateProvider(r.sw)
	cl := r.device("C").(*ColorLight)
	cl.InitHk()
	r.sw.autoOff.Close()

	a := r.fd.Analog("2")
	idx := 1 // colour lights come first, then dimmable lights
	if res := p.SetDeviceBrightness(idx, 42); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("absolute brightness = %+v, want errAutoOffClosed", res)
	}
	if res := p.AdjustDeviceBrightness(idx, 10); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("relative brightness = %+v, want errAutoOffClosed", res)
	}
	if a.Calls() != 0 || a.Reads() != 0 {
		t.Errorf("brightness output touched after close: writes %d reads %d", a.Calls(), a.Reads())
	}
	if err := cl.writeRgbw(1, 2, 3, 4); !errors.Is(err, errAutoOffClosed) {
		t.Errorf("colour write = %v, want errAutoOffClosed", err)
	}
	cl.updateHue(120)
	if n := r.fd.rgbws["4"].Calls(); n != 0 {
		t.Errorf("colour output written %d times after close", n)
	}
}

// Admission is counted in flight (Close waits for it) and checked again after
// a wait for cmdMu and after a preliminary read: a brightness request queued
// behind a blocked one, and a relative one held in its read, write nothing
// once Close ran.
func TestAutoOffReview5_RecheckAfterWaitAndRead(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "D", DigitalOutName: "fake|d_out|1", AnalogOutName: "fake|a_out|2", AutoOffSeconds: 10},
		{Name: "E", DigitalOutName: "fake|d_out|3", AnalogOutName: "fake|a_out|4", AutoOffSeconds: 10},
	}}, true)
	d := r.device("D").(*DimmableLight)
	e := r.device("E").(*DimmableLight)
	a, b := r.fd.Analog("2"), r.fd.Analog("4")

	wgate := a.BlockNextWrite()
	first, second, third := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() { first <- d.setBrightness(30) }()
	recv(t, "first write", wgate.Entered())
	go func() { second <- d.setBrightness(50) }() // waits for cmdMu
	rgate := b.BlockNextRead()
	go func() { third <- e.adjustBrightness(10) }()
	recv(t, "relative read", rgate.Entered())

	closed := make(chan struct{})
	go func() { r.sw.autoOff.Close(); close(closed) }()
	waitFor(t, "closed", func() bool { return r.sw.autoOff.checkOpen() != nil })
	notReturned(t, "Close (secondary writes in flight)", closed)
	rgate.Release()
	if err := recv(t, "relative", third); !errors.Is(err, errAutoOffClosed) {
		t.Errorf("relative after its read = %v, want errAutoOffClosed", err)
	}
	wgate.Release()
	if err := recv(t, "first", first); err != nil {
		t.Errorf("first (already in the driver) = %v", err)
	}
	if err := recv(t, "second", second); !errors.Is(err, errAutoOffClosed) {
		t.Errorf("queued brightness = %v, want errAutoOffClosed", err)
	}
	recv(t, "Close", closed)
	if got := r.ahist("2"); got != "30@0s" {
		t.Errorf("brightness history = %q, want only the write already in the driver", got)
	}
	if n := b.Calls(); n != 0 {
		t.Errorf("relative request wrote %d times", n)
	}
}

// ---- finding 6: unmanaged timed requests respect timed-control closure ----

func TestTimedReview6_RequestsRefusedAfterClose(t *testing.T) {
	t.Run("sent after Close", func(t *testing.T) {
		h := newAOHarness(t, false) // not enabled: every device unmanaged
		m := h.digital("Fan", "fake|d_out|1", false)
		h.tc.Close()
		if err := h.tc.SetValueFor(m, true, time.Minute); !errors.Is(err, errTimedClosed) {
			t.Fatalf("set_for after Close = %v, want errTimedClosed", err)
		}
		if m.out.Calls() != 0 || m.out.Reads() != 0 {
			t.Fatalf("driver calls after Close: writes %d reads %d", m.out.Calls(), m.out.Reads())
		}
	})
	t.Run("queued behind a blocked request", func(t *testing.T) {
		h := newAOHarness(t, false)
		m := h.digital("Fan", "fake|d_out|1", false)
		gate := m.out.BlockNextWrite()
		first, second := make(chan error, 1), make(chan error, 1)
		go func() { first <- h.tc.SetValueFor(m, true, time.Minute) }()
		recv(t, "first write", gate.Entered())
		atLock := make(chan struct{})
		h.tc.testHookBeforeDeviceLock = func() { close(atLock) }
		go func() { second <- h.tc.SetValueFor(m, false, time.Minute) }()
		recv(t, "second at the device lock", atLock)
		h.tc.Close()
		gate.Release()
		if err := recv(t, "first", first); err != nil {
			t.Fatalf("first = %v", err)
		}
		if err := recv(t, "second", second); !errors.Is(err, errTimedClosed) {
			t.Fatalf("queued = %v, want errTimedClosed", err)
		}
		if got := h.dhist(m); got != "on@0s" {
			t.Fatalf("history = %q, want only the write already in the driver", got)
		}
		if n := h.clk.Pending(); n != 0 {
			t.Fatalf("%d timers left", n)
		}
	})
	t.Run("closed during prior-state capture", func(t *testing.T) {
		h := newAOHarness(t, false)
		m := h.digital("Fan", "fake|d_out|1", false)
		gate := m.out.BlockNextRead()
		res := make(chan error, 1)
		go func() { res <- h.tc.SetValueFor(m, true, time.Minute) }()
		recv(t, "prior-state read", gate.Entered())
		h.tc.Close()
		gate.Release()
		if err := recv(t, "request", res); !errors.Is(err, errTimedClosed) {
			t.Fatalf("request = %v, want errTimedClosed", err)
		}
		if m.out.Calls() != 0 {
			t.Fatal("wrote after Close")
		}
	})
	t.Run("revert that consumed its token", func(t *testing.T) {
		h := newAOHarness(t, false)
		m := h.digital("Fan", "fake|d_out|1", false)
		if err := h.tc.SetValueFor(m, true, 5*sec); err != nil {
			t.Fatal(err)
		}
		h.tc.testHookBeforeRevertDispatch = func() { h.tc.Close() }
		h.clk.Advance(5 * sec)
		if got := h.dhist(m); got != "on@0s" {
			t.Fatalf("history = %q, want no revert after Close", got)
		}
	})
	t.Run("provider reports the refusal", func(t *testing.T) {
		r := newAORig(t)
		r.setup(&SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1"}}}, true)
		p := NewStateProvider(r.sw)
		r.sw.timed.Close()
		if res := p.SetDeviceValueFor(0, true, 60); !errors.Is(res.Error, errTimedClosed) {
			t.Fatalf("set_for = %+v, want errTimedClosed", res)
		}
		if n := r.fd.Digital("1").Calls(); n != 0 {
			t.Fatalf("%d writes", n)
		}
	})
}

// ---- finding 7: one Shelly light component through d_out and a_out ----

func TestAutoOffReview7_PowerAliasWarning(t *testing.T) {
	const digital = "shelly:dimmer-1:light0"
	for _, tt := range []struct {
		name             string
		dPeriod, aPeriod time.Duration
		wantWarn         bool
	}{
		{"digital configured", 10 * sec, 0, true},
		{"analog configured", 0, 30 * sec, true},
		{"both", 10 * sec, 30 * sec, true},
		{"neither", 0, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newAOHarness(t, true)
			d := h.digital("Lamp switch", digital, false)
			a := h.analog("Lamp dimmer", digital+":brightness", 0)
			as := aspec(a, tt.aPeriod)
			as.PowerAlias = digital
			warnings := h.setEntries(dspec(d, tt.dPeriod), as)
			var got []string
			for _, w := range warnings {
				if strings.Contains(w, "same power channel") {
					got = append(got, w)
				}
			}
			if !tt.wantWarn {
				if len(got) != 0 {
					t.Fatalf("warnings = %q, want none", got)
				}
				return
			}
			if len(got) != 1 || !strings.Contains(got[0], "Lamp switch") || !strings.Contains(got[0], "Lamp dimmer") ||
				!strings.Contains(got[0], "independent") {
				t.Fatalf("warnings = %q, want one naming both devices and saying the timers are independent", warnings)
			}
		})
	}
}

// ---- finding 8: a mixed-role analog output's startup default ----

// The reviewer's device order: an analog-only dimmer with a period first,
// then a dimmer with separate power using the same analog output as
// brightness, with a DefaultSetpoint; a later button names a missing device,
// so Setup fails. Nothing is written to the load, and the Q11 warning is
// logged before any device is built.
func TestAutoOffReview8_MixedRoleSkipsStartupSetpoint(t *testing.T) {
	cfg := func() *SwKit {
		return &SwKit{
			DimmableLights: []DimmableLightConfig{
				{Name: "Strip", AnalogOutName: "fake|a_out|3", AutoOffSeconds: 30},
				{Name: "Desk", DigitalOutName: "fake|d_out|2", AnalogOutName: "fake|a_out|3", DefaultSetpoint: 80},
			},
			Buttons: []ButtonConfig{{Name: "B", EventInputName: "fake|push_event|1", ControlDevices: []string{"single_press:on:Missing"}}},
		}
	}
	t.Run("enabled: no write, warning", func(t *testing.T) {
		r := newAORig(t)
		if err := r.trySetup(cfg(), true); err == nil {
			t.Fatal("Setup succeeded")
		}
		if n := r.fd.Analog("3").Calls(); n != 0 {
			t.Fatalf("startup setpoint written %d times to the shared analog output", n)
		}
		if n := r.fd.Digital("2").Calls(); n != 0 {
			t.Fatalf("power output written %d times", n)
		}
		if !strings.Contains(r.log.String(), "fake|a_out|3 is brightness for Desk and power for Strip") ||
			!strings.Contains(r.log.String(), "DefaultSetpoint is not written at startup") {
			t.Fatalf("warning missing:\n%s", r.log.String())
		}
	})
	t.Run("not enabled: written as before", func(t *testing.T) {
		r := newAORig(t)
		_ = r.trySetup(cfg(), false)
		if got := r.ahist("3"); got != "80@0s" {
			t.Fatalf("history = %q, want the setpoint written", got)
		}
	})
	t.Run("separate outputs: written as before", func(t *testing.T) {
		r := newAORig(t)
		r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
			{Name: "Strip", AnalogOutName: "fake|a_out|3", AutoOffSeconds: 30},
			{Name: "Desk", DigitalOutName: "fake|d_out|2", AnalogOutName: "fake|a_out|4", DefaultSetpoint: 80, AutoOffSeconds: 10},
		}}, true)
		if got := r.ahist("4"); got != "80@0s" {
			t.Fatalf("history = %q, want the setpoint written", got)
		}
		if strings.Contains(r.log.String(), "WARN") {
			t.Fatalf("unexpected warning:\n%s", r.log.String())
		}
	})
	t.Run("successful setup warns once", func(t *testing.T) {
		r := newAORig(t)
		c := cfg()
		c.Buttons = nil
		r.setup(c, true)
		if n := strings.Count(r.log.String(), "is brightness for Desk"); n != 1 {
			t.Fatalf("mixed-role warning logged %d times:\n%s", n, r.log.String())
		}
	})
}

// CHG-001 full review finding 5: mixed roles are classified by the resolved
// output, not the config spelling. The analog-only load is on "1", the
// brightness-role dimmer names the same output as "01" (a driver alias, as
// Wago resolves both to one output). With a later button that fails to
// resolve, Setup fails after the devices were constructed: nothing was
// written to the shared output, and the warning names the resolved output.
// Aliased power outputs share one entry.
func TestAutoOffFullReview5_MixedRoleByResolvedOutput(t *testing.T) {
	t.Run("aliased analog output, failing setup", func(t *testing.T) {
		r := newAORig(t)
		r.fd.Alias("01", "1")
		err := r.trySetup(&SwKit{
			DimmableLights: []DimmableLightConfig{
				{Name: "Strip", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 30},
				{Name: "Desk", DigitalOutName: "fake|d_out|2", AnalogOutName: "fake|a_out|01", DefaultSetpoint: 80},
			},
			Buttons: []ButtonConfig{{Name: "B", EventInputName: "fake|push_event|1", ControlDevices: []string{"single_press:on:Missing"}}},
		}, true)
		if err == nil {
			t.Fatal("Setup succeeded")
		}
		if n := r.fd.Analog("1").Calls(); n != 0 {
			t.Fatalf("startup setpoint written %d times to the shared output (history %q)", n, r.ahist("1"))
		}
		if !strings.Contains(r.log.String(), "fake|a_out|1 is brightness for Desk and power for Strip") ||
			!strings.Contains(r.log.String(), "DefaultSetpoint is not written at startup") {
			t.Fatalf("warning missing:\n%s", r.log.String())
		}
		if n := strings.Count(r.log.String(), "is brightness for Desk"); n != 1 {
			t.Fatalf("mixed-role warning logged %d times", n)
		}
	})
	t.Run("aliased power output: one shared entry", func(t *testing.T) {
		r := newAORig(t)
		r.fd.Alias("05", "5")
		r.setup(&SwKit{
			Lights:  []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|5", AutoOffSeconds: 30}},
			Outlets: []OutletConfig{{Name: "O", DigitalOutName: "fake|d_out|05", AutoOffSeconds: 10}},
		}, true)
		r.device("O").SetValue(true)
		r.wantDeadline("L", 10*sec)
		r.wantDeadline("O", 10*sec)
		if !strings.Contains(r.log.String(), "output fake|d_out|5 is shared by L, O") {
			t.Fatalf("shared-output warning missing:\n%s", r.log.String())
		}
	})
}

// The Shelly power alias of an analog output carries that output's own
// device id spelling; the driver matches ids case-insensitively, so the
// digital output of the same Light component may report a differently cased
// String(). The alias warning still names both.
func TestAutoOffFullReview5_PowerAliasCaseInsensitive(t *testing.T) {
	h := newAOHarness(t, true)
	d := h.digital("Lamp switch", "shelly|d_out|Dimmer-1:light:0", false)
	a := h.analog("Lamp dimmer", "shelly|a_out|dimmer-1:light:0", 0)
	as := aspec(a, 30*sec)
	as.PowerAlias = "shelly|d_out|dimmer-1:light:0"
	var got []string
	for _, w := range h.setEntries(dspec(d, 0), as) {
		if strings.Contains(w, "same power channel") {
			got = append(got, w)
		}
	}
	if len(got) != 1 || !strings.Contains(got[0], "Lamp switch") || !strings.Contains(got[0], "Lamp dimmer") {
		t.Fatalf("warnings = %q, want one naming both devices", got)
	}
}

// ---- finding 9: the exported button constructor subscribes ----

func TestReview9_NewButtonSubscribesImmediately(t *testing.T) {
	out := newFakeDigitalOutput("fake|d_out|1", false)
	light := NewLight(LightConfig{Name: "L"}, out, log.New(nil))
	emitter := &subscribeEmitter{name: "e"}
	NewButton(ButtonConfig{Name: "B", DisableHomekit: true}, emitter,
		[]ControlDevice{{dev: light, e: drivers.PushEventSinglePress, verb: "on"}}, log.New(nil))
	if n := emitter.Subscriptions(); n != 1 {
		t.Fatalf("subscriptions = %d, want 1", n)
	}
	emitter.Emit(drivers.PushEventSinglePress)
	if !out.Hardware() {
		t.Fatal("event did not run the control action")
	}
}

// ---- finding 11: a no-op on invalidates every overlapping read ----

// The rule (noopOnLocked), pinned: an off sampled after the no-op's own
// level read (a wall switch-off in between) and published after the no-op is
// discarded too; the next observation pass reads the off and clears the
// deadline.
func TestAutoOffAC4_AnalogNoopOnDiscardsEveryOverlappingReadUntilNextPass(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 60)
	h.setEntries(aspec(m, 10*sec))
	e := h.entry(m)

	noopRead := m.out.BlockNextRead() // the no-op's own level read
	res := make(chan error, 1)
	go func() { _, err := h.c.setPower(m, true); res <- err }()
	recv(t, "no-op read", noopRead.Entered()) // sampled 60
	m.out.SetHardware(0)                      // wall switch off
	obsRead := m.out.BlockNextRead()
	done := make(chan struct{})
	go func() { h.c.observe(t.Context(), e); close(done) }()
	recv(t, "observer read", obsRead.Entered()) // sampled 0, after the no-op's read
	noopRead.Release()
	if err := recv(t, "no-op", res); err != nil {
		t.Fatal(err)
	}
	h.wantDeadline(m, 10*sec)
	obsRead.Release()
	recv(t, "observe", done)
	h.wantDeadline(m, 10*sec) // discarded (conservative rule)
	h.observe(m)              // next pass
	h.wantDeadline(m, -1)
}

// ---- finding 12: cheap lock and cancellation fixes ----

// setEntries asks an analog member for its range before taking c.mu.
type rangeProbeMember struct {
	*testLevelMember
	c         *autoOffController
	heldInRng bool
}

func (m *rangeProbeMember) levelRange() (int, int) {
	if m.c.mu.TryLock() {
		m.c.mu.Unlock()
	} else {
		m.heldInRng = true
	}
	return m.testLevelMember.levelRange()
}

func TestAutoOffReview12_LevelRangeOutsideControllerMutex(t *testing.T) {
	h := newAOHarness(t, true)
	m := &rangeProbeMember{testLevelMember: h.analog("Lamp", "fake|a_out|1", 0), c: h.c}
	h.setEntries(autoOffMemberSpec{Member: m, Period: 10 * sec, PowerOutput: m.out.String(), Driver: "fake", AnalogOnly: true})
	if m.heldInRng {
		t.Fatal("levelRange called with the controller mutex held")
	}
}

// A read is not admitted once the reader's context is cancelled.
func TestAutoOffReview12_NoReadAfterCancel(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, 10*sec))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h.c.observe(ctx, h.entry(m))
	if n := m.out.Reads(); n != 0 {
		t.Fatalf("%d reads after cancel", n)
	}
}

// No wake timer is created after the reader was stopped during its pass.
func TestAutoOffReview12_NoWakeTimerAfterClose(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	var mu sync.Mutex
	stopped, late := false, 0
	h.c.afterFunc = func(d time.Duration, f func()) func() {
		mu.Lock()
		if stopped {
			late++
		}
		mu.Unlock()
		return h.clk.AfterFunc(d, f)
	}
	gate := m.out.BlockNextRead()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { h.c.runReader(ctx, []*autoOffEntry{h.entry(m)}); close(done) }()
	recv(t, "read", gate.Entered())
	closed := make(chan struct{})
	go func() { h.c.Close(); close(closed) }() // waits for the read
	waitFor(t, "closed", h.isClosed)
	mu.Lock()
	stopped = true
	mu.Unlock()
	cancel() // what Close does to the readers Start started
	gate.Release()
	recv(t, "reader", done)
	recv(t, "Close", closed)
	mu.Lock()
	defer mu.Unlock()
	if late != 0 {
		t.Fatalf("%d timers created after Close", late)
	}
}

// withSlot drops its in-flight count only after releasing the slot: with the
// controller mutex held (so the holder cannot finish its accounting), the
// slot is already free.
func TestAutoOffReview12_SlotReleasedBeforeInflightDrops(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	e := h.entry(m)
	m.out.SetReadError(errors.New("unreadable")) // toggle: unknown state, no publish step
	gate := m.out.BlockNextRead()
	done := make(chan struct{})
	go func() { _, _ = h.c.toggle(m); close(done) }()
	recv(t, "toggle read", gate.Entered())
	h.c.mu.Lock()
	gate.Release()
	waitFor(t, "slot released while the in-flight count is still held", func() bool {
		if e.slot.TryLock() {
			e.slot.Unlock()
			return true
		}
		return false
	})
	h.c.mu.Unlock()
	recv(t, "toggle", done)
}
