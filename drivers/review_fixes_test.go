package drivers

import (
	"context"
	"testing"
	"time"

	"github.com/hubertat/swkit/drivers/shelly"
	"github.com/hubertat/swkit/drivers/shelly/components"
	"github.com/hubertat/swkit/drivers/shelly/events"
	"github.com/hubertat/swkit/logging"
	"github.com/stianeikeland/go-rpio/v4"
)

// Regression tests for the driver findings of the CHG-001 core review.

func within(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// barrierInput wraps a Wago digital input; its IsHealthy waits at a barrier
// before asking the real WagoDI (which takes the driver's read lock).
type barrierInput struct {
	*WagoDI
	entered chan struct{}
	release chan struct{}
}

func (b *barrierInput) IsHealthy() bool {
	close(b.entered)
	<-b.release
	return b.WagoDI.IsHealthy()
}

// pollBarrierInput wraps a Wago digital input; its first GetState waits at a
// barrier before reading the real WagoDI (driver read lock).
type pollBarrierInput struct {
	*WagoDI
	entered chan struct{}
	release chan struct{}
	once    bool
}

func (b *pollBarrierInput) GetState() (bool, error) {
	if !b.once {
		b.once = true
		close(b.entered)
		<-b.release
	}
	return b.WagoDI.GetState()
}

// Finding 4, second half: Close stops the detectors outside the driver lock.
// A detector poll waiting to read its input (driver read lock) when Close
// runs finishes, and Close with it, instead of Close holding the lock while
// Stop waits for that poll.
func TestWagoCloseWhileDetectorPolls(t *testing.T) {
	wio := &WagoIO{isReady: true, totalDI: 1, inputStates: make([]bool, 1), lastPollOk: time.Now()}
	wio.inputs = []WagoDI{{driver: wio, index: 0}}
	in := &pollBarrierInput{WagoDI: &wio.inputs[0], entered: make(chan struct{}), release: make(chan struct{})}
	det := NewPushEventDetector(in, "0", &PushEventDetectorConfig{PollInterval: time.Millisecond}, logging.NewLogger(logging.PrefixPushEvt))
	wio.pushers = []*PushEventDetector{det}
	det.Start()
	within(t, "poll at the input", in.entered)

	closed := make(chan struct{})
	go func() { _ = wio.Close(); close(closed) }()
	select { // let Close reach Stop
	case <-closed:
		t.Fatal("Close returned while a poll was in progress")
	case <-time.After(50 * time.Millisecond):
	}
	close(in.release)
	within(t, "Close", closed)
}

// Finding 4, the reviewer's reproduction: a health check of a push-event
// detector is inside its input's IsHealthy (Wago) when the Wago driver is
// closed. Close must finish once the health check can, instead of the two
// waiting for each other (detector mutex vs driver mutex). No Modbus server
// is needed.
func TestWagoCloseWhileDetectorHealthCheck(t *testing.T) {
	wio := &WagoIO{isReady: true, totalDI: 1, inputStates: make([]bool, 1), lastPollOk: time.Now()}
	wio.inputs = []WagoDI{{driver: wio, index: 0}}
	in := &barrierInput{WagoDI: &wio.inputs[0], entered: make(chan struct{}), release: make(chan struct{})}
	det := NewPushEventDetector(in, "0", nil, logging.NewLogger(logging.PrefixPushEvt))
	wio.pushers = []*PushEventDetector{det}

	health := make(chan struct{})
	go func() { det.IsHealthy(); close(health) }()
	within(t, "health check in the input", in.entered)

	closed := make(chan struct{})
	go func() { _ = wio.Close(); close(closed) }()
	// Give Close the chance to take the driver lock (or finish) before the
	// health check proceeds to the driver.
	select {
	case <-closed:
	case <-time.After(50 * time.Millisecond):
	}
	close(in.release)
	within(t, "health check", health)
	within(t, "Close", closed)
}

// gatedInput is a DigitalInput whose GetState waits at a gate once.
type gatedInput struct {
	entered chan struct{}
	release chan struct{}
	first   bool
}

func (g *gatedInput) GetState() (bool, error) {
	if !g.first {
		g.first = true
		close(g.entered)
		<-g.release
	}
	return false, nil
}
func (g *gatedInput) String() string  { return "gated" }
func (g *gatedInput) IsHealthy() bool { return true }

// Stop does not hold the detector's mutex while handing the stop to a poll
// loop that needs it (to publish its health) to finish the pass in progress.
func TestPushEventDetectorStopDuringPoll(t *testing.T) {
	in := &gatedInput{entered: make(chan struct{}), release: make(chan struct{})}
	det := NewPushEventDetector(in, "0", &PushEventDetectorConfig{PollInterval: time.Millisecond}, logging.NewLogger(logging.PrefixPushEvt))
	det.Start()
	within(t, "poll in GetState", in.entered)
	stopped := make(chan struct{})
	go func() { det.Stop(); close(stopped) }()
	select { // let Stop reach the handoff
	case <-stopped:
		t.Fatal("Stop returned while a poll was in progress")
	case <-time.After(50 * time.Millisecond):
	}
	close(in.release)
	within(t, "Stop", stopped)
}

// Finding 7: a Shelly Light component's level output names the digital
// output of the same component as its power-channel alias.
func TestShellyAnalogOutputPowerChannelAlias(t *testing.T) {
	aout := &ShellyAnalogOutput{deviceId: "shellyplus010v-ABC", lightNo: 0}
	dout := &ShellyOutput{deviceId: "shellyplus010v-ABC", switchNo: 0, kind: outputKindLight}
	var _ PowerChannelAliased = aout
	if got, want := aout.PowerChannelAlias(), dout.String(); got != want {
		t.Fatalf("alias = %q, want %q", got, want)
	}
	if aout.PowerChannelAlias() == aout.String() {
		t.Fatal("alias equals the analog output's own String()")
	}
	sw := &ShellyOutput{deviceId: "shellyplus010v-ABC", switchNo: 0, kind: outputKindSwitch}
	if aout.PowerChannelAlias() == sw.String() {
		t.Fatal("alias names the relay, not the light")
	}
}

// Finding 10: a filtered GPIO input is seeded before the filter loop starts
// and publishes its state atomically; a pin change filtered while readers
// call GetState is race-free. Run with -race.
func TestGpioFilteredStateRace(t *testing.T) {
	mem := newStubGpioMemory()
	mem.pins[6] = rpio.High
	gp := &GpIO{mem: mem, FilterInputsMs: 3}
	if err := gp.Setup(context.Background(), []string{"gpio|d_in|6"}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer gp.Close()
	in, err := gp.GetDigitalInput("6")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := in.GetState(); err != nil || !st {
		t.Fatalf("seeded state = %v, %v; want true", st, err)
	}
	mem.mu.Lock()
	mem.pins[6] = rpio.Low
	mem.mu.Unlock()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := in.GetState()
		if err != nil {
			t.Fatal(err)
		}
		if !st {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("filtered state never followed the pin")
		}
	}
}

// Finding 12: Shelly input events are fired after ioMu is released, so a
// handler that waits on something registering a callback (which takes ioMu)
// cannot block it.
func TestShellyInputEventsFiredOutsideIoMu(t *testing.T) {
	logger := logging.NewLogger(logging.PrefixShelly)
	in := &ShellyInput{deviceId: plus10vId, inputNo: 0, logger: logger}
	she := &ShellyIO{logger: logger, inputs: []*ShellyInput{in}, inputLastEvent: map[string]time.Time{}}
	var heldInHandler bool
	fired := false
	if err := in.Subscribe(PushEventSinglePress, func(PushEvent) {
		fired = true
		if she.ioMu.TryLock() {
			she.ioMu.Unlock()
		} else {
			heldInHandler = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	she.dispatchEvents(plus10vId, []shelly.Event{{ComponentType: components.ComponentTypeInput, ComponentId: 0, EventType: events.ShellyEventSinglePush}})
	if !fired {
		t.Fatal("handler not fired")
	}
	if heldInHandler {
		t.Fatal("handler ran with ioMu held")
	}
}
