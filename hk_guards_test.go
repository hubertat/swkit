package swkit

import (
	"context"
	"strings"
	"testing"

	"github.com/brutella/hap/characteristic"
	"github.com/charmbracelet/log"
	drivers "github.com/hubertat/swkit/drivers"
)

// R2-F7: with HomeKit enabled for a device but no accessory initialised (no
// PIN configured, or a sync before StartHomeKit), Sync must not touch
// HomeKit fields.
func TestSyncWithoutHomeKitAccessory(t *testing.T) {
	logger := log.New(nil)
	li := NewLight(LightConfig{Name: "L"}, drivers.NewMockOutput("l"), logger)
	ou := NewOutlet(OutletConfig{Name: "O"}, drivers.NewMockOutput("o"), logger)
	dl := NewDimmableLight(DimmableLightConfig{Name: "D"}, drivers.NewMockOutput("d"), drivers.NewMockAnalogOutput("a", 0, 100), logger)

	for _, dev := range []Device{li, ou, dl} {
		for _, force := range []bool{true, false} {
			if err := dev.Sync(force); err != nil {
				t.Errorf("%s Sync(%v) = %v, want nil", dev.Name(), force, err)
			}
		}
	}

	// Once initialised, Sync works as before.
	li.InitHk()
	ou.InitHk()
	for _, dev := range []Device{li, ou} {
		if err := dev.Sync(true); err != nil {
			t.Errorf("%s Sync after InitHk = %v", dev.Name(), err)
		}
	}
}

// R9-F2: a push event before HomeKit is initialised (or with no PIN at all)
// still runs the control actions and does not panic; after InitHk it is
// published to HomeKit as well.
func TestButtonEventBeforeHomeKit(t *testing.T) {
	logger := log.New(nil)
	out := newFakeDigitalOutput("fake|d_out|1", false)
	light := NewLight(LightConfig{Name: "L"}, out, logger)
	emitter := &subscribeEmitter{name: "e"}
	b := NewButton(ButtonConfig{Name: "B"}, emitter,
		[]ControlDevice{{dev: light, e: drivers.PushEventSinglePress, verb: "toggle"}}, logger)
	if err := b.start(); err != nil {
		t.Fatalf("start: %v", err)
	}

	emitter.Emit(drivers.PushEventSinglePress)
	if !out.Hardware() {
		t.Fatal("control action did not run for an event before InitHk")
	}

	b.InitHk()
	emitter.Emit(drivers.PushEventLongPress)
	if got := b.ss.Load().ProgrammableSwitchEvent.Value(); got != characteristic.ProgrammableSwitchEventLongPress {
		t.Errorf("HomeKit event after InitHk = %d, want long press", got)
	}
}

// R8-F1/R9-F1, AC9 (failed setup): buttons subscribe only after Setup's last
// fallible step. An input that fires as soon as it is subscribed, followed
// by a later button that fails to resolve, leaves the input unsubscribed and
// nothing written.
func TestSetupFailureSubscribesNoButton(t *testing.T) {
	fd := newFakeIoDriver("fake")
	fd.Emitter("1").onSubscribe = drivers.PushEventSinglePress
	sw := &SwKit{
		extraDrivers: []drivers.IoDriver{fd},
		Lights:       []LightConfig{{Name: "L1", DigitalOutName: "fake|d_out|1"}},
		Buttons: []ButtonConfig{
			{Name: "B1", EventInputName: "fake|push_event|1", ControlDevices: []string{"single_press:on:L1"}},
			{Name: "B2", EventInputName: "fake|push_event|2", ControlDevices: []string{"single_press:on:Missing"}},
		},
	}
	err := sw.Setup(context.Background(), log.New(nil))
	if err == nil || !strings.Contains(err.Error(), "Missing") {
		t.Fatalf("Setup error = %v, want the unresolved control device", err)
	}
	if n := fd.Emitter("1").Subscriptions(); n != 0 {
		t.Errorf("first button subscribed %d times before Setup failed", n)
	}
	if out := fd.Digital("1"); out.Calls() != 0 {
		t.Errorf("light output written %d times by a failed Setup", out.Calls())
	}
}

// AC14 (partly): a button with HomeKit enabled whose input fires at
// subscription, with no HomeKit initialised, does not panic and performs its
// control action. (Its auto-off deadline is covered with the controller.)
func TestSetupButtonFiringAtSubscription(t *testing.T) {
	fd := newFakeIoDriver("fake")
	fd.Emitter("1").onSubscribe = drivers.PushEventSinglePress
	sw := &SwKit{
		extraDrivers: []drivers.IoDriver{fd},
		Lights:       []LightConfig{{Name: "L1", DigitalOutName: "fake|d_out|1"}},
		Buttons: []ButtonConfig{
			{Name: "B1", EventInputName: "fake|push_event|1", ControlDevices: []string{"single_press:on:L1"}},
		},
	}
	if err := sw.Setup(context.Background(), log.New(nil)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	if n := fd.Emitter("1").Subscriptions(); n != 1 {
		t.Errorf("button subscribed %d times, want 1", n)
	}
	if !fd.Digital("1").Hardware() {
		t.Error("button event at subscription did not switch the light on")
	}
}
