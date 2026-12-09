package swkit

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	drivers "github.com/hubertat/swkit/drivers"
)

// Step 5 (devices and wiring): the real device types routed through the
// controller that Setup builds, with fake outputs and the fake clock.

// aoRig is one SwKit instance set up on a fake driver with a fake clock.
type aoRig struct {
	t   *testing.T
	clk *aoClock
	fd  *fakeIoDriver
	sw  *SwKit
	log *syncBuffer
}

// newAORig returns a fake driver named "fake" whose outputs use a fresh fake
// clock. Pre-create or script outputs on rig.fd before calling setup.
func newAORig(t *testing.T) *aoRig {
	clk := newAOClock()
	fd := newFakeIoDriver("fake")
	fd.now = clk.Now
	return &aoRig{t: t, clk: clk, fd: fd}
}

// setup runs Setup on sw (auto-off enabled when enabled) and closes the
// instance when the test ends.
func (r *aoRig) setup(sw *SwKit, enabled bool) *SwKit {
	r.t.Helper()
	if err := r.trySetup(sw, enabled); err != nil {
		r.t.Fatalf("Setup: %v", err)
	}
	r.t.Cleanup(func() { _ = sw.Close() })
	return sw
}

func (r *aoRig) trySetup(sw *SwKit, enabled bool) error {
	sw.extraDrivers = append(sw.extraDrivers, r.fd)
	sw.clockHooks = &swkitClockHooks{now: r.clk.Now, afterFunc: r.clk.AfterFunc}
	if enabled {
		sw.EnableAutoOff()
	}
	if r.log == nil {
		r.log = &syncBuffer{}
	}
	r.sw = sw
	return sw.Setup(r.t.Context(), log.New(r.log))
}

// deadline is the running deadline of the named device relative to the
// clock's start, or -1 if none.
func (r *aoRig) deadline(name string) time.Duration {
	at, ok := r.sw.AutoOffDeadline(name)
	if !ok {
		return -1
	}
	return at.Sub(r.clk.start)
}

func (r *aoRig) wantDeadline(name string, want time.Duration) {
	r.t.Helper()
	if got := r.deadline(name); got != want {
		r.t.Fatalf("deadline of %s = %v, want %v (-1 = none) at t=%v", name, got, want, r.clk.Since())
	}
}

func (r *aoRig) device(name string) Controllable {
	r.t.Helper()
	dev, ok := r.sw.resolveControllable(name)
	if !ok {
		r.t.Fatalf("device %s not found", name)
	}
	return dev
}

func (r *aoRig) dhist(id string) string {
	return history(r.clk, r.fd.Digital(id).Writes(), onOff)
}

func (r *aoRig) ahist(id string) string {
	return history(r.clk, r.fd.Analog(id).Writes(), func(v int) string { return fmt.Sprint(v) })
}

// waitReads waits until the observer (or anyone) read out at least n times.
func waitReads(t *testing.T, what string, n int, reads func() int) {
	t.Helper()
	waitFor(t, what, func() bool { return reads() >= n })
}

// ---- AC3 per real device type ----

func TestAutoOffAC3_RealDeviceTypes(t *testing.T) {
	for _, tt := range []struct {
		name   string
		sw     func() *SwKit
		hist   func(r *aoRig) string
		expect string
	}{
		{"Light", func() *SwKit {
			return &SwKit{Lights: []LightConfig{{Name: "D", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}
		}, func(r *aoRig) string { return r.dhist("1") }, "on@0s off@10s on@10s off@14s"},
		{"Outlet", func() *SwKit {
			return &SwKit{Outlets: []OutletConfig{{Name: "D", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}
		}, func(r *aoRig) string { return r.dhist("1") }, "on@0s off@10s on@10s off@14s"},
		{"ColorLight", func() *SwKit {
			return &SwKit{ColorLights: []ColorLightConfig{{Name: "D", DigitalOutName: "fake|d_out|1", RgbwOutName: "fake|rgbw_out|2", AutoOffSeconds: 10}}}
		}, func(r *aoRig) string { return r.dhist("1") }, "on@0s off@10s on@10s off@14s"},
		{"DimmableLight", func() *SwKit {
			return &SwKit{DimmableLights: []DimmableLightConfig{{Name: "D", DigitalOutName: "fake|d_out|1", AnalogOutName: "fake|a_out|2", AutoOffSeconds: 10}}}
		}, func(r *aoRig) string { return r.dhist("1") }, "on@0s off@10s on@10s off@14s"},
		{"DimmableLight analog-only", func() *SwKit {
			return &SwKit{DimmableLights: []DimmableLightConfig{{Name: "D", AnalogOutName: "fake|a_out|2", AutoOffSeconds: 10}}}
		}, func(r *aoRig) string { return r.ahist("2") }, "100@0s 0@10s 100@10s 0@14s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newAORig(t)
			r.setup(tt.sw(), true)
			dev := r.device("D")

			dev.SetValue(true)
			r.wantDeadline("D", 10*sec)
			r.clk.Advance(10 * sec) // switched off at the deadline
			r.wantDeadline("D", -1)

			dev.SetValue(true)
			r.clk.Advance(4 * sec)
			dev.SetValue(false) // cancels the timer
			r.wantDeadline("D", -1)
			r.clk.Advance(20 * sec) // nothing at the old deadline (20s)
			if got := tt.hist(r); got != tt.expect {
				t.Fatalf("history = %q, want %q", got, tt.expect)
			}
		})
	}
}

// ---- AC4 through the real light paths ----

// Brightness on a light with a separate power output restarts a running
// period after the write landed, and starts none when no deadline runs.
func TestAutoOffAC4_DimmableTouchAfterBrightnessWrite(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "D", DigitalOutName: "fake|d_out|1", AnalogOutName: "fake|a_out|2", AutoOffSeconds: 10},
	}}, true)
	dl := r.device("D").(*DimmableLight)

	dl.SetBrightness(30) // off: no deadline
	r.wantDeadline("D", -1)

	dl.SetValue(true)
	r.clk.Advance(4 * sec)
	dl.SetBrightness(50)
	r.wantDeadline("D", 14*sec)
	if err := applyVerb(dl, "brightness_up", 10); err != nil {
		t.Fatal(err)
	}
	r.clk.Advance(sec)
	if err := applyVerb(dl, "brightness_down", 10); err != nil {
		t.Fatal(err)
	}
	r.wantDeadline("D", 15*sec)

	// A rejected brightness write does not renew the period.
	r.fd.Analog("2").SetWriteError(errors.New("rejected"))
	r.clk.Advance(sec)
	dl.SetBrightness(70)
	r.wantDeadline("D", 15*sec)
	if got := r.ahist("2"); got != "30@0s 50@4s 60@4s 50@5s" {
		t.Errorf("level history = %q", got)
	}
}

func TestAutoOffAC4_ColorLightTouchAfterColourWrite(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{ColorLights: []ColorLightConfig{
		{Name: "C", DigitalOutName: "fake|d_out|1", RgbwOutName: "fake|rgbw_out|2", AutoOffSeconds: 10},
	}}, true)
	cl := r.device("C").(*ColorLight)
	cl.InitHk() // the colour callbacks read the HomeKit characteristics

	cl.updateHue(120) // off: no deadline
	r.wantDeadline("C", -1)

	cl.SetValue(true)
	r.clk.Advance(4 * sec)
	cl.updateBrightness(40)
	r.wantDeadline("C", 14*sec)
	r.clk.Advance(sec)
	cl.updateSaturation(50)
	r.wantDeadline("C", 15*sec)
	if n := len(r.fd.rgbws["2"].Writes()); n != 3 {
		t.Errorf("colour writes = %d, want 3", n)
	}
}

// Analog-only: every level is a power write; a dim-down that gets the slot
// after the expiry starts from off and stays off, one that gets it first
// writes the lower level and restarts the period.
func TestAutoOffAC4_AnalogOnlyRealLight(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
	}}, true)
	dl := r.device("A").(*DimmableLight)
	out := r.fd.Analog("1")

	dl.SetBrightness(60)
	r.wantDeadline("A", 10*sec)
	r.clk.Advance(2 * sec)
	dl.SetBrightness(0) // the minimum is off
	r.wantDeadline("A", -1)
	dl.SetBrightness(60)
	r.clk.Advance(3 * sec)
	if err := applyVerb(dl, "brightness_down", 10); err != nil { // first: 50, period restarts
		t.Fatal(err)
	}
	r.wantDeadline("A", 15*sec)

	out.SetLag(5 * sec)                                          // readings still show 50 after the expiry
	r.clk.Advance(10 * sec)                                      // expiry writes 0
	if err := applyVerb(dl, "brightness_down", 10); err != nil { // after the expiry: stays off
		t.Fatal(err)
	}
	r.wantDeadline("A", -1)
	if got := r.ahist("1"); got != "60@0s 0@2s 60@2s 50@5s 0@15s 0@15s" {
		t.Fatalf("history = %q", got)
	}
	if out.Hardware() != 0 {
		t.Fatalf("light left at %d", out.Hardware())
	}

	// Toggle right after the expiry acts on the state after it: on.
	dl.Toggle()
	r.wantDeadline("A", 25*sec)
	if out.Hardware() != 50 {
		t.Errorf("toggle restored %d, want the remembered 50", out.Hardware())
	}
}

// The provider's adjust_brightness on an analog-only member is one command
// under the slot as well.
func TestAutoOffAC4_ProviderAdjustAnalogOnly(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
	}}, true)
	p := NewStateProvider(r.sw)
	if res := p.SetDeviceBrightness(0, 60); res.Error != nil || !res.NewState {
		t.Fatalf("set brightness = %+v", res)
	}
	r.fd.Analog("1").SetLag(time.Minute)
	r.clk.Advance(10 * sec) // expiry
	if res := p.AdjustDeviceBrightness(0, -10); res.Error != nil {
		t.Fatalf("adjust = %+v", res)
	}
	r.wantDeadline("A", -1)
	if got := r.ahist("1"); got != "60@0s 0@10s 0@10s" {
		t.Fatalf("history = %q", got)
	}
	r.fd.Analog("1").SetReadError(errors.New("unreadable"))
	r.clk.Advance(time.Minute) // past the trust window: the read decides
	if res := p.AdjustDeviceBrightness(0, 10); res.Error == nil || !errors.Is(res.Error, errBrightnessRead) {
		t.Fatalf("adjust with unreadable level = %+v, want a read error", res)
	}
}

// Two analog-only members of one output: off through one, then on through
// the other before the driver's reading changes, writes the on.
func TestAutoOffAC4_TwoRealAnalogMembers(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
		{Name: "B", AnalogOutName: "fake|a_out|1"},
	}}, true)
	r.fd.Analog("1").SetLag(time.Minute)
	r.device("A").SetValue(true)
	r.device("A").SetValue(false)
	r.device("B").SetValue(true)
	if got := r.ahist("1"); got != "100@0s 0@0s 100@0s" {
		t.Fatalf("history = %q", got)
	}
	r.wantDeadline("B", 10*sec)
	r.wantDeadline("A", 10*sec)
}

// ---- AC9 through Setup and the provider ----

// A toggle through the provider on a closed controller is a failed result
// and makes no driver call, read or write; so is a set.
func TestAutoOffAC9_ProviderToggleOnClosedController(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}, true)
	out := r.fd.Digital("1")
	p := NewStateProvider(r.sw)

	r.sw.autoOff.Close()
	reads, calls := out.Reads(), out.Calls()
	if res := p.ToggleDevice(0); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("toggle on closed controller = %+v, want errAutoOffClosed", res)
	}
	if res := p.SetDevice(0, true); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("set on closed controller = %+v, want errAutoOffClosed", res)
	}
	if res := p.SetDeviceValueFor(0, true, 60); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("set_for on closed controller = %+v, want errAutoOffClosed", res)
	}
	if out.Reads() != reads || out.Calls() != calls {
		t.Errorf("driver calls after close: reads %d→%d, writes %d→%d", reads, out.Reads(), calls, out.Calls())
	}
}

// The same for brightness commands on member dimmable lights.
func TestAutoOffAC9_ProviderBrightnessOnClosedController(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
		{Name: "D", DigitalOutName: "fake|d_out|2", AnalogOutName: "fake|a_out|3", AutoOffSeconds: 10},
	}}, true)
	p := NewStateProvider(r.sw)
	r.sw.autoOff.Close()
	powerReads := r.fd.Digital("2").Reads()
	a := r.fd.Analog("1")
	reads, calls := a.Reads(), a.Calls()
	if res := p.SetDeviceBrightness(0, 50); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("analog-only brightness = %+v", res)
	}
	if res := p.AdjustDeviceBrightness(0, 10); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("analog-only adjust = %+v", res)
	}
	if a.Reads() != reads || a.Calls() != calls {
		t.Errorf("driver calls after close: reads %d→%d, writes %d→%d", reads, a.Reads(), calls, a.Calls())
	}
	// With a separate power output the brightness write lands (it is not a
	// power write); the readback of the power state is refused.
	if res := p.SetDeviceBrightness(1, 50); !errors.Is(res.Error, errAutoOffClosed) {
		t.Errorf("digital light brightness readback = %+v", res)
	}
	if n := r.fd.Digital("2").Reads(); n != powerReads {
		t.Errorf("power output read %d times after close", n-powerReads)
	}
}

// set and set_for through the provider acknowledge the requested state on a
// lagging driver (no readback), and the command sets the deadline.
func TestAutoOffAC9_ProviderSetAndSetForAcknowledge(t *testing.T) {
	r := newAORig(t)
	r.fd.Digital("1").SetLag(time.Minute)
	r.fd.Digital("2").SetLag(time.Minute)
	r.setup(&SwKit{Lights: []LightConfig{
		{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10},
		{Name: "M", DigitalOutName: "fake|d_out|2", AutoOffSeconds: 10},
	}}, true)
	p := NewStateProvider(r.sw)
	if res := p.SetDevice(0, true); res.Error != nil || !res.NewState {
		t.Errorf("set = %+v, want acknowledged on", res)
	}
	if res := p.SetDeviceValueFor(1, true, 5); res.Error != nil || !res.NewState {
		t.Errorf("set_for = %+v, want acknowledged on", res)
	}
	r.wantDeadline("L", 10*sec)
	r.wantDeadline("M", 10*sec)
	r.clk.Advance(10 * sec)
	if got := r.dhist("2"); got != "on@0s off@5s" {
		t.Errorf("set_for history = %q", got)
	}
	if got := r.dhist("1"); got != "on@0s off@10s" {
		t.Errorf("set history = %q", got)
	}
}

// A failed Setup closes the controller (second guard): with an input that
// fires at subscription and a later button that fails to resolve, nothing
// was subscribed or written and nothing more is admitted.
func TestAutoOffAC9_FailedSetupClosesController(t *testing.T) {
	r := newAORig(t)
	r.fd.Emitter("1").onSubscribe = drivers.PushEventSinglePress
	sw := &SwKit{
		Lights: []LightConfig{{Name: "L1", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
		Buttons: []ButtonConfig{
			{Name: "B1", EventInputName: "fake|push_event|1", ControlDevices: []string{"single_press:on:L1"}},
			{Name: "B2", EventInputName: "fake|push_event|2", ControlDevices: []string{"single_press:on:Missing"}},
		},
	}
	if err := r.trySetup(sw, true); err == nil {
		t.Fatal("Setup succeeded")
	}
	if n := r.fd.Emitter("1").Subscriptions(); n != 0 {
		t.Errorf("button subscribed %d times", n)
	}
	out := r.fd.Digital("1")
	if out.Calls() != 0 || out.Reads() != 0 {
		t.Errorf("failed Setup touched the output: writes %d reads %d", out.Calls(), out.Reads())
	}
	sw.autoOff.mu.Lock()
	closed := sw.autoOff.closed
	sw.autoOff.mu.Unlock()
	if !closed {
		t.Error("controller of the failed Setup is not closed")
	}
	sw.lights[0].SetValue(true) // a late command on the failed candidate
	if out.Calls() != 0 {
		t.Error("closed controller admitted a command")
	}
	if r.clk.Pending() != 0 {
		t.Errorf("%d timers left by the failed Setup", r.clk.Pending())
	}
}

// ---- AC10: the mock driver through Setup, concurrently ----

func TestAutoOffAC10_MockDriverConcurrentRace(t *testing.T) {
	clk := newAOClock()
	sw := &SwKit{
		FakeDriver: &drivers.MockIoDriver{},
		Lights:     []LightConfig{{Name: "L", DigitalOutName: "mock_driver|d_out|1", AutoOffSeconds: 5}},
		Outlets:    []OutletConfig{{Name: "O", DigitalOutName: "mock_driver|d_out|2", AutoOffSeconds: 7}},
		DimmableLights: []DimmableLightConfig{
			{Name: "D", DigitalOutName: "mock_driver|d_out|3", AnalogOutName: "mock_driver|a_out|4", AutoOffSeconds: 3},
			{Name: "A", AnalogOutName: "mock_driver|a_out|5", AutoOffSeconds: 4},
			{Name: "A2", AnalogOutName: "mock_driver|a_out|5"},
		},
		clockHooks: &swkitClockHooks{now: clk.Now, afterFunc: clk.AfterFunc},
	}
	sw.EnableAutoOff()
	if err := sw.Setup(t.Context(), log.New(nil)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	p := NewStateProvider(sw)
	n := len(p.GetState().Devices)

	stop := make(chan struct{})
	var wg sync.WaitGroup
	worker := func(f func(i int)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				f(i)
			}
		}()
	}
	worker(func(i int) { p.ToggleDevice(i % n) })
	worker(func(i int) { p.SetDevice(i%n, i%2 == 0) })
	worker(func(i int) { p.SetDeviceBrightness(1+i%3, (i*17)%101) })
	worker(func(i int) { p.AdjustDeviceBrightness(1+i%3, 10-(i%3)*10) })
	worker(func(i int) { p.SetDeviceValueFor(i%n, i%3 == 0, 1+i%9) })
	worker(func(int) { p.GetState() })
	worker(func(i int) {
		for _, d := range sw.getDevices() {
			_ = d.Sync(i%5 == 0)
		}
	})
	worker(func(int) { clk.Advance(700 * time.Millisecond) })

	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	close(stop)
	wg.Wait()
	if err := sw.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// ---- AC11: Setup logs the shared-output and mixed-role warnings ----

func TestAutoOffAC11_SetupLogsWarnings(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{
		Lights:  []LightConfig{{Name: "Hall", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 60}},
		Outlets: []OutletConfig{{Name: "Hall socket", DigitalOutName: "fake|d_out|1"}},
		DimmableLights: []DimmableLightConfig{
			{Name: "Desk", DigitalOutName: "fake|d_out|2", AnalogOutName: "fake|a_out|3"},
			{Name: "Strip", AnalogOutName: "fake|a_out|3", AutoOffSeconds: 30},
		},
	}, true)
	out := r.log.String()
	var warns []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "WARN") {
			warns = append(warns, line)
		}
	}
	if len(warns) != 2 {
		t.Fatalf("warnings = %d, want 2:\n%s", len(warns), out)
	}
	if !strings.Contains(out, "fake|d_out|1 is shared by Hall, Hall socket") {
		t.Errorf("shared-output warning missing:\n%s", out)
	}
	if !strings.Contains(out, "fake|a_out|3 is brightness for Desk and power for Strip") {
		t.Errorf("mixed-role warning missing:\n%s", out)
	}
	// The unconfigured member shares the deadline.
	r.device("Hall socket").SetValue(true)
	r.wantDeadline("Hall", 60*sec)
	r.wantDeadline("Hall socket", 60*sec)
}

// ---- AC14: entry points ----

// A button with HomeKit enabled whose input fires as soon as it is
// subscribed, with no HomeKit initialised (no PIN): no panic, the control
// action runs and the light gets its deadline.
func TestAutoOffAC14_ButtonFiresAtSubscription(t *testing.T) {
	r := newAORig(t)
	r.fd.Emitter("1").onSubscribe = drivers.PushEventSinglePress
	r.setup(&SwKit{
		Lights:  []LightConfig{{Name: "L1", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
		Buttons: []ButtonConfig{{Name: "B1", EventInputName: "fake|push_event|1", ControlDevices: []string{"single_press:on:L1"}}},
	}, true)
	if !r.fd.Digital("1").Hardware() {
		t.Fatal("button event at subscription did not switch the light on")
	}
	r.wantDeadline("L1", 10*sec)
	r.clk.Advance(10 * sec)
	if got := r.dhist("1"); got != "on@0s off@10s" {
		t.Fatalf("history = %q", got)
	}
}

// A device found on at start gets a full period from the first observation
// pass; an outside switch-on later gets one from the pass that sees it.
func TestAutoOffAC14_FoundOnAtStartAndOutsideSwitchOn(t *testing.T) {
	r := newAORig(t)
	r.fd.Digital("1").SetHardware(true)
	r.setup(&SwKit{
		Lights:  []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
		Outlets: []OutletConfig{{Name: "O", DigitalOutName: "fake|d_out|2", AutoOffSeconds: 20}},
	}, true)
	waitFor(t, "deadline from the first pass", func() bool { return r.deadline("L") == 10*sec })
	// The reader has finished its pass once its wake timer is scheduled
	// (next to L's expiry timer); advance only then.
	waitFor(t, "reader idle", func() bool { return r.clk.Pending() >= 2 })

	r.fd.Digital("2").SetHardware(true) // wall switch, at t=0
	r.clk.Advance(sec)                  // wakes the reader
	waitFor(t, "deadline from the outside switch-on", func() bool { return r.deadline("O") >= 0 })
	if d := r.deadline("O"); d < 20*sec || d > 21*sec {
		t.Fatalf("outside switch-on deadline = %v, want 20s + the pass time", d)
	}
	r.clk.Advance(9 * sec)
	if got := r.dhist("1"); got != "off@10s" {
		t.Fatalf("history = %q", got)
	}
}

// A command issued through the provider at the first moment the instance is
// reachable, at startup and right after a reload's provider swap, on a
// lagging driver, gets its deadline from the command.
func TestAutoOffAC14_ProviderCommandAtStartupAndAfterReload(t *testing.T) {
	r := newAORig(t)
	out := r.fd.Digital("1")
	out.SetLag(time.Minute)
	cfg := func() *SwKit {
		return &SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}
	}
	old := r.setup(cfg(), true)
	p := NewStateProvider(old)
	if res := p.SetDevice(0, true); res.Error != nil || !res.NewState {
		t.Fatalf("set at startup = %+v", res)
	}
	r.wantDeadline("L", 10*sec)

	r.clk.Advance(3 * sec)
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := r.setup(cfg(), true) // shares the fake driver and its outputs
	p.Reload(fresh)
	if res := p.ToggleDevice(0); res.Error != nil {
		t.Fatalf("toggle after reload = %+v", res)
	}
	// The new instance has no trust: the lagging reading (off) decides the
	// toggle, which switches on, and the command sets the deadline.
	r.wantDeadline("L", 13*sec)
	if res := p.SetDevice(0, true); res.Error != nil {
		t.Fatal(res.Error)
	}
	r.wantDeadline("L", 13*sec)
	r.clk.Advance(10 * sec)
	if got := r.dhist("1"); got != "on@0s on@3s on@3s off@13s" {
		t.Fatalf("history = %q", got)
	}
}

// emitOnSubscribeAsync is an input that is already running: once a handler
// is subscribed, an event is delivered from the input's own goroutine,
// concurrently with the rest of Setup.
type emitOnSubscribeAsync struct {
	subscribeEmitter
	delivered chan struct{}
}

func (e *emitOnSubscribeAsync) Subscribe(ev drivers.PushEvent, h func(drivers.PushEvent)) error {
	_ = e.subscribeEmitter.Subscribe(ev, h)
	go func() {
		h(drivers.PushEventSinglePress)
		close(e.delivered)
	}()
	return nil
}

type asyncEmitterDriver struct {
	*fakeIoDriver
	em *emitOnSubscribeAsync
}

func (d asyncEmitterDriver) GetPushEventEmitter(string) (drivers.PushEventEmitter, error) {
	return d.em, nil
}

// The event is delivered while Setup is still returning: Setup is held at its
// very end (after the buttons subscribed and observation started) until the
// input's own goroutine has delivered the event and its action finished.
func TestAutoOffAC14_ButtonEventWhileSetupReturns(t *testing.T) {
	r := newAORig(t)
	em := &emitOnSubscribeAsync{subscribeEmitter: subscribeEmitter{name: "async"}, delivered: make(chan struct{})}
	sw := &SwKit{
		extraDrivers: []drivers.IoDriver{asyncEmitterDriver{fakeIoDriver: newFakeIoDriver("btn"), em: em}},
		Lights:       []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
		Buttons:      []ButtonConfig{{Name: "B", EventInputName: "btn|push_event|1", ControlDevices: []string{"single_press:on:L"}}},
	}
	heldUntilEvent := false
	sw.testHookSetupReturn = func() {
		recv(t, "button event before Setup returns", em.delivered)
		heldUntilEvent = true
	}
	r.setup(sw, true)
	if !heldUntilEvent {
		t.Fatal("Setup returned before the event was delivered")
	}
	r.wantDeadline("L", 10*sec)
	r.clk.Advance(10 * sec)
	if got := r.dhist("1"); got != "on@0s off@10s" {
		t.Fatalf("history = %q", got)
	}
}

// Setup alone (the cmd/tui path, auto-off not enabled): commands reach the
// output, no deadline is ever set and nothing observes the outputs;
// set_for(on, 60 s) with a 5 s period stays on 60 s and then reverts.
func TestAutoOffAC14_SetupAloneRunsNoTimers(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{
		Lights:         []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 5}},
		DimmableLights: []DimmableLightConfig{{Name: "A", AnalogOutName: "fake|a_out|2", AutoOffSeconds: 5}},
	}, false)
	p := NewStateProvider(r.sw)
	st := p.GetState()
	if st.AutoOffRunning {
		t.Fatal("state says auto-off timers run without EnableAutoOff")
	}
	if got := st.Devices[0]; got.Name != "L" || got.AutoOffSeconds != 5 {
		t.Errorf("configured period held for display = %+v, want L with 5s", got)
	}
	// The provider read the outputs once; nothing else may read them.
	baseReads := r.fd.Digital("1").Reads()
	if res := p.SetDevice(0, true); res.Error != nil {
		t.Fatal(res.Error)
	}
	r.device("A").SetValue(true)
	r.clk.Advance(time.Hour)
	r.wantDeadline("L", -1)
	r.wantDeadline("A", -1)
	if !r.fd.Digital("1").Hardware() || r.fd.Analog("2").Hardware() != 100 {
		t.Fatal("devices switched off without auto-off enabled")
	}
	if n := r.fd.Digital("1").Reads() - baseReads; n != 0 {
		t.Errorf("output read %d times: something observes it", n)
	}
	for _, d := range p.GetState().Devices {
		if !d.AutoOffAt.IsZero() {
			t.Errorf("%s reports a deadline without timers: %v", d.Name, d.AutoOffAt)
		}
	}

	if res := p.SetDevice(0, false); res.Error != nil {
		t.Fatal(res.Error)
	}
	start := r.clk.Since()
	if res := p.SetDeviceValueFor(0, true, 60); res.Error != nil || !res.NewState {
		t.Fatalf("set_for = %+v", res)
	}
	r.clk.Advance(59 * sec)
	if !r.fd.Digital("1").Hardware() {
		t.Fatal("switched off before the set_for duration")
	}
	r.clk.Advance(sec)
	ws := r.fd.Digital("1").Writes()
	last := ws[len(ws)-1]
	if last.Value || last.At.Sub(r.clk.start) != start+60*sec {
		t.Fatalf("last write = %v at %v, want off at %v", last.Value, last.At.Sub(r.clk.start), start+60*sec)
	}
}

// A context that is cancelled stops the observer; Close still works.
func TestAutoOffSetupContextStopsObserver(t *testing.T) {
	r := newAORig(t)
	sw := &SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}
	sw.extraDrivers = []drivers.IoDriver{r.fd}
	sw.clockHooks = &swkitClockHooks{now: r.clk.Now, afterFunc: r.clk.AfterFunc}
	sw.EnableAutoOff()
	ctx, cancel := context.WithCancel(context.Background())
	if err := sw.Setup(ctx, log.New(nil)); err != nil {
		t.Fatal(err)
	}
	waitReads(t, "first pass", 1, r.fd.Digital("1").Reads)
	cancel()
	if err := sw.Close(); err != nil {
		t.Fatal(err)
	}
}

// ---- review finding 13: wiring tests tightened ----

// AC4: a real scene step is a command: an "on" step arms the deadline, a
// repeated activation renews it, a brightness step on an analog-only member
// is a power write, and the off state clears both.
func TestAutoOffAC4_RealSceneSteps(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{
		Lights:         []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
		DimmableLights: []DimmableLightConfig{{Name: "A", AnalogOutName: "fake|a_out|2", AutoOffSeconds: 20}},
		Scenes: []SceneConfig{{
			Name:    "S",
			Devices: []string{"L", "A"},
			States: []SceneStateConfig{
				{Name: "Off", Actions: []string{"off:L", "off:A"}},
				{Name: "On", Actions: []string{"on:L", "brightness:60:A"}},
			},
		}},
	}, true)
	sc := r.sw.scenes[0]
	if err := sc.Activate(1); err != nil {
		t.Fatal(err)
	}
	r.wantDeadline("L", 10*sec)
	r.wantDeadline("A", 20*sec)
	r.clk.Advance(4 * sec)
	if err := sc.Activate(1); err != nil {
		t.Fatal(err)
	}
	r.wantDeadline("L", 14*sec)
	r.wantDeadline("A", 24*sec)
	r.clk.Advance(sec)
	if err := sc.Activate(0); err != nil {
		t.Fatal(err)
	}
	r.wantDeadline("L", -1)
	r.wantDeadline("A", -1)
	r.clk.Advance(time.Minute)
	if got := r.dhist("1"); got != "on@0s on@4s off@5s" {
		t.Errorf("light history = %q", got)
	}
	if got := r.ahist("2"); got != "60@0s 60@4s 0@5s" {
		t.Errorf("level history = %q", got)
	}
}

// AC4: a brightness write blocked in a different driver from the power
// output does not delay that output's expiry: the off is written at the
// deadline while the brightness request is still blocked; the brightness
// lands afterwards and renews nothing.
func TestAutoOffAC4_BlockedBrightnessOnOtherDriverDoesNotDelayExpiry(t *testing.T) {
	r := newAORig(t)
	fd2 := newFakeIoDriver("fake2")
	fd2.now = r.clk.Now
	r.setup(&SwKit{
		extraDrivers: []drivers.IoDriver{fd2},
		DimmableLights: []DimmableLightConfig{
			{Name: "D", DigitalOutName: "fake|d_out|1", AnalogOutName: "fake2|a_out|1", AutoOffSeconds: 10},
		},
	}, true)
	dl := r.device("D").(*DimmableLight)
	dl.SetValue(true)
	r.clk.Advance(9 * sec)

	gate := fd2.Analog("1").BlockNextWrite()
	bri := make(chan struct{})
	go func() { dl.SetBrightness(50); close(bri) }()
	recv(t, "brightness write", gate.Entered())
	r.clk.Advance(sec) // the deadline
	if got := r.dhist("1"); got != "on@0s off@10s" {
		t.Fatalf("power history at the deadline = %q (brightness still blocked)", got)
	}
	notReturned(t, "brightness request", bri)
	r.clk.Advance(2 * sec)
	gate.Release()
	recv(t, "brightness request", bri)
	r.wantDeadline("D", -1)
	if got := history(r.clk, fd2.Analog("1").Writes(), func(v int) string { return fmt.Sprint(v) }); got != "50@12s" {
		t.Errorf("brightness history = %q", got)
	}
}

// AC9: old and new instance share the outputs. On the old one an expiry off
// (output 1) and an ordinary on (output 2) are inside the driver, and further
// commands are queued behind each. Close crosses its bound and returns; the
// new instance is set up; then exactly those two writes land, the queued
// commands write nothing, the late results set no deadline on the old
// instance, and the new instance gives the device it finds on a full period.
func TestAutoOffAC9_SharedOutputsOldAndNewInstance(t *testing.T) {
	r := newAORig(t)
	cfg := func() *SwKit {
		return &SwKit{
			Lights:  []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
			Outlets: []OutletConfig{{Name: "O", DigitalOutName: "fake|d_out|2", AutoOffSeconds: 60}},
		}
	}
	old := r.setup(cfg(), true)
	out1, out2 := r.fd.Digital("1"), r.fd.Digital("2")
	oldL, oldO := old.lights[0], old.outlets[0]
	oldL.SetValue(true)

	g1 := out1.BlockNextWrite()
	expired := make(chan struct{})
	go func() { r.clk.Advance(10 * sec); close(expired) }()
	recv(t, "expiry write", g1.Entered())
	g2 := out2.BlockNextWrite()
	onDone := make(chan error, 1)
	go func() { onDone <- oldO.setValue(true) }()
	recv(t, "on write", g2.Entered())

	queuedL, queuedO, queuedT := make(chan error, 1), make(chan error, 1), make(chan error, 1)
	go func() { queuedL <- oldL.setValue(true) }()
	go func() { queuedO <- oldO.setValue(false) }()
	go func() { queuedT <- oldO.toggle() }()

	closed := make(chan struct{})
	go func() { _ = old.Close(); close(closed) }()
	waitFor(t, "old controller closed", func() bool { return old.autoOff.checkOpen() != nil })
	notReturned(t, "Close inside the bound", closed)
	r.clk.Advance(autoOffCloseWait) // the bound expires with both writes still inside
	recv(t, "Close at its bound", closed)

	reads := out1.Reads()
	fresh := r.setup(cfg(), true) // shares the fake driver and its outputs
	waitReads(t, "new instance's first pass", reads+1, out1.Reads)

	g1.Release()
	g2.Release()
	recv(t, "expiry", expired)
	if err := recv(t, "on", onDone); err != nil {
		t.Fatalf("admitted on = %v", err)
	}
	for _, q := range []chan error{queuedL, queuedO, queuedT} {
		if err := recv(t, "queued command", q); !errors.Is(err, errAutoOffClosed) {
			t.Errorf("queued command = %v, want errAutoOffClosed", err)
		}
	}
	if got := r.dhist("1"); got != "on@0s off@20s" {
		t.Errorf("output 1 history = %q, want the expiry off landing late", got)
	}
	if got := r.dhist("2"); got != "on@20s" {
		t.Errorf("output 2 history = %q, want only the admitted on", got)
	}
	if _, ok := old.autoOff.deadlineOf(oldO); ok {
		t.Error("late on set a deadline on the closed instance")
	}
	// The new instance finds output 2 on: a full period from its next pass.
	r.clk.Advance(autoOffObserveEvery)
	waitFor(t, "new deadline", func() bool { _, ok := fresh.autoOff.deadlineOf(fresh.outlets[0]); return ok })
	at, _ := fresh.autoOff.deadlineOf(fresh.outlets[0])
	if d := at.Sub(r.clk.start); d < 80*sec || d > 81*sec {
		t.Errorf("new instance deadline = %v, want a full 60 s from its pass at ~20.5 s", d)
	}
}

// AC9: the provider's readback after a successful toggle is refused when the
// instance closes in between: the toggle's write landed, the result is the
// closed refusal, and no read is made after the closure.
func TestAutoOffAC9_ProviderClosedBetweenCommandAndReadback(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}, true)
	out := r.fd.Digital("1")
	stopObserver(t, r, out.Reads)
	p := NewStateProvider(r.sw)

	gate := out.BlockNextWrite()
	res := make(chan error, 1)
	go func() { res <- p.ToggleDevice(0).Error }()
	recv(t, "toggle write", gate.Entered())
	closed := make(chan struct{})
	go func() { r.sw.autoOff.Close(); close(closed) }()
	waitFor(t, "closed", func() bool { return r.sw.autoOff.checkOpen() != nil })
	reads := out.Reads()
	gate.Release()
	if err := recv(t, "toggle", res); !errors.Is(err, errAutoOffClosed) {
		t.Fatalf("toggle result = %v, want errAutoOffClosed from the readback", err)
	}
	recv(t, "Close", closed)
	if !out.Hardware() {
		t.Fatal("the toggle's write did not land")
	}
	if n := out.Reads() - reads; n != 0 {
		t.Fatalf("%d reads after closure", n)
	}
}

// AC11: two real devices with the same name on different outputs have
// independent timers and reported state, by device identity.
func TestAutoOffAC11_SameNamedDevicesByIdentity(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{Lights: []LightConfig{
		{Name: "Hall", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10},
		{Name: "Hall", DigitalOutName: "fake|d_out|2", AutoOffSeconds: 20},
	}}, true)
	first, second := r.sw.lights[0], r.sw.lights[1]
	second.SetValue(true)
	if _, ok := r.sw.autoOff.deadlineOf(first); ok {
		t.Fatal("the first Hall got the second's deadline")
	}
	if at, ok := r.sw.autoOff.deadlineOf(second); !ok || at.Sub(r.clk.start) != 20*sec {
		t.Fatalf("second Hall deadline = %v %v, want 20s", at, ok)
	}
	st := NewStateProvider(r.sw).GetState()
	if d := st.Devices[0]; d.AutoOffSeconds != 10 || !d.AutoOffAt.IsZero() {
		t.Errorf("first Hall state = %d s, %v", d.AutoOffSeconds, d.AutoOffAt)
	}
	if d := st.Devices[1]; d.AutoOffSeconds != 20 || d.AutoOffAt.Sub(r.clk.start) != 20*sec {
		t.Errorf("second Hall state = %d s, %v", d.AutoOffSeconds, d.AutoOffAt)
	}
	r.clk.Advance(20 * sec)
	if got := r.dhist("1"); got != "" {
		t.Errorf("first Hall written: %q", got)
	}
	if got := r.dhist("2"); got != "on@0s off@20s" {
		t.Errorf("second Hall history = %q", got)
	}
}

// AC11: two configured aliases of one output through Setup share one
// deadline with the shortest period, whichever is commanded, and Setup warns.
func TestAutoOffAC11_BothAliasesConfiguredThroughSetup(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{
		Lights:  []LightConfig{{Name: "Lamp", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 30}},
		Outlets: []OutletConfig{{Name: "Socket", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}},
	}, true)
	if !strings.Contains(r.log.String(), "fake|d_out|1 is shared by Lamp, Socket; they share one timer with the shortest period (10s)") {
		t.Fatalf("warning missing:\n%s", r.log.String())
	}
	lamp, socket := r.sw.lights[0], r.sw.outlets[0]
	lamp.SetValue(true)
	for _, m := range []autoOffMember{lamp, socket} {
		if at, ok := r.sw.autoOff.deadlineOf(m); !ok || at.Sub(r.clk.start) != 10*sec {
			t.Fatalf("%s deadline = %v %v, want the shared 10s", m.Name(), at, ok)
		}
	}
	r.clk.Advance(5 * sec)
	socket.SetValue(true) // through the other alias: renews the shared one
	r.clk.Advance(10 * sec)
	if got := r.dhist("1"); got != "on@0s on@5s off@15s" {
		t.Fatalf("history = %q", got)
	}
}
