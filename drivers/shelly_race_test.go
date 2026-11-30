package drivers

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hubertat/swkit/drivers/shelly"
	"github.com/hubertat/swkit/drivers/shelly/components"
	"github.com/hubertat/swkit/drivers/shelly/events"
	"github.com/hubertat/swkit/logging"
	"github.com/hubertat/swkit/mqtt"
)

// concurrentMessenger is a messenger that is safe to call from several
// goroutines (lightTestMessenger records the last request unsynchronised).
type concurrentMessenger struct{}

func (concurrentMessenger) SendRequest(string, mqtt.RpcRequest) error { return nil }

// newUnmatchedPlus10vIO is newPlus10vIO without the initial matchDevices
// call: the outputs are unbound until a (late) match.
func newUnmatchedPlus10vIO(t *testing.T) *ShellyIO {
	t.Helper()
	dev, err := shelly.NewShellyDevice(plus10vId, concurrentMessenger{})
	if err != nil {
		t.Fatalf("NewShellyDevice: %v", err)
	}
	if err := dev.FillStatus(shelly.GetStatus{
		Light0: []byte(`{"id":0,"output":false,"brightness":50}`),
		Input0: []byte(`{"id":0,"state":null}`),
	}); err != nil {
		t.Fatalf("FillStatus: %v", err)
	}
	logger := logging.NewLogger(logging.PrefixShelly)
	she := &ShellyIO{
		logger:            logger,
		devices:           []*shelly.ShellyDevice{dev},
		outputLastChanged: map[string]time.Time{},
		inputLastEvent:    map[string]time.Time{},
		prevSwitchStates:  map[string]bool{},
		analogOutputs:     []*ShellyAnalogOutput{{deviceId: plus10vId, lightNo: 0}},
		inputs:            []*ShellyInput{{deviceId: plus10vId, inputNo: 0, logger: logger}},
	}
	she.outputs = []*ShellyOutput{{deviceId: plus10vId, switchNo: 0, kind: outputKindLight, ioMu: &she.ioMu}}
	return she
}

// Output reads race with late device matching, which binds each output's
// device under ioMu while readers access the output without it. Run with
// -race.
func TestShellyOutputReadsDuringLateMatching(t *testing.T) {
	she := newUnmatchedPlus10vIO(t)
	out := she.outputs[0]
	aout := she.analogOutputs[0]
	in := she.inputs[0]

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		if err := she.matchDevices(); err != nil {
			t.Errorf("matchDevices: %v", err)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 200; i++ {
			_, _ = out.GetState()
			out.IsHealthy()
			_ = out.Set(i%2 == 0)
			_, _ = aout.GetState()
			aout.IsHealthy()
			_, _ = in.GetState()
			in.IsHealthy()
		}
	}()
	close(start)
	wg.Wait()

	if on, err := out.GetState(); err != nil || on {
		t.Errorf("after matching GetState = (%v, %v), want (false, nil)", on, err)
	}
}

// R9-F3: an output's state callback is registered (by Light/Outlet InitHk)
// while a write to that output, and the status handling it triggers, may
// already be running. The status handler reads the callback under ioMu, so
// registration must take ioMu as well. Run with -race.
func TestShellyStateCallbackRegistrationDuringWrite(t *testing.T) {
	she := newUnmatchedPlus10vIO(t)
	if err := she.matchDevices(); err != nil {
		t.Fatalf("matchDevices: %v", err)
	}
	out := she.outputs[0]
	dev := she.devices[0]

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		// An expiry-style write followed by the status update it produces.
		defer wg.Done()
		<-start
		for i := 0; i < 200; i++ {
			on := i%2 == 0
			_ = out.Set(on)
			before := she.captureOutputStates(plus10vId)
			status := `{"id":0,"output":false}`
			if on {
				status = `{"id":0,"output":true}`
			}
			_ = dev.UpdateFromStatus(shelly.GetStatus{Light0: []byte(status)})
			she.notifyStateChanges(before, "test", "NotifyStatus")
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 50; i++ {
			if err := out.SetOnStateUpdate(func(bool) {}); err != nil {
				t.Errorf("SetOnStateUpdate: %v", err)
				return
			}
		}
	}()
	close(start)
	wg.Wait()
}

// A button subscribing to a Shelly input (Setup subscribes buttons late,
// possibly while events already arrive) races with dispatchEvents firing the
// input's subscriptions. Run with -race.
func TestShellyInputSubscribeDuringEvents(t *testing.T) {
	she := newUnmatchedPlus10vIO(t)
	in := she.inputs[0]
	ev := []shelly.Event{{ComponentType: components.ComponentTypeInput, ComponentId: 0, EventType: events.ShellyEventSinglePush}}

	var fired atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for range 200 {
			she.dispatchEvents(plus10vId, ev)
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for range 50 {
			if err := in.Subscribe(PushEventSinglePress, func(PushEvent) { fired.Add(1) }); err != nil {
				t.Errorf("Subscribe: %v", err)
			}
		}
	}()
	close(start)
	wg.Wait()

	she.dispatchEvents(plus10vId, ev)
	if got := fired.Load(); got < 50 {
		t.Errorf("handlers fired %d times after all subscriptions, want at least 50", got)
	}
}

// Outputs are created with the driver's ioMu; one without it refuses to
// register a callback instead of assigning it unsynchronised.
func TestShellyOutputCallbackNeedsDriverLock(t *testing.T) {
	var mu sync.RWMutex
	if err := newShellyOutput(&mu, plus10vId, 0, outputKindSwitch).SetOnStateUpdate(func(bool) {}); err != nil {
		t.Errorf("SetOnStateUpdate with driver lock: %v", err)
	}
	if err := (&ShellyOutput{deviceId: plus10vId}).SetOnStateUpdate(func(bool) {}); err == nil {
		t.Error("SetOnStateUpdate without driver lock succeeded")
	}
}
