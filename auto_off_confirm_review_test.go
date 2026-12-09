package swkit

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"

	"github.com/charmbracelet/log"
)

// Regression tests for the CHG-001 confirmation review (new findings 1-7 and
// the test remarks), one scenario per finding.

// ---- finding 2: an older read must not overwrite a newer remembered level ----

// The reviewer's scenario: read A of an analog-only member captures 60 and
// is held in the driver; read B starts later, captures 80 (set at the dimmer)
// and publishes it; then A resumes and publishes. A is older than what was
// applied, so the level to restore stays 80: after an outside off, the next
// on writes 80. Each poll still returns its own raw value. The held read is
// either a state provider poll or the device's own GetBrightness.
func TestAutoOffConfirmReview2_OlderReadKeepsNewerRestoreLevel(t *testing.T) {
	for _, tt := range []struct {
		name  string
		older func(p *SwKitProvider, dl *DimmableLight) int // returns the reported brightness
	}{
		{"provider poll", func(p *SwKitProvider, _ *DimmableLight) int { return p.GetState().Devices[0].Brightness }},
		{"device GetBrightness", func(_ *SwKitProvider, dl *DimmableLight) int {
			b, err := dl.GetBrightness()
			if err != nil {
				return -1
			}
			return b
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := newAORig(t)
			r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
				{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
			}}, true)
			dl := r.device("A").(*DimmableLight)
			out := r.fd.Analog("1")
			stopObserver(t, r, out.Reads)
			p := NewStateProvider(r.sw)

			dl.SetBrightness(60)
			if ds := p.GetState().Devices[0]; ds.Brightness != 60 {
				t.Fatalf("provider brightness = %d, want 60 (confirmed)", ds.Brightness)
			}

			gate := out.BlockNextRead()
			defer gate.Release()
			aDone := make(chan int, 1)
			go func() { aDone <- tt.older(p, dl) }()
			<-gate.Entered() // A captured 60 and is held

			out.SetHardware(80)
			if ds := p.GetState().Devices[0]; ds.Brightness != 80 {
				t.Fatalf("poll B brightness = %d, want 80", ds.Brightness)
			}
			gate.Release()
			if got := <-aDone; got != 60 {
				t.Fatalf("read A reported %d, want its own reading 60", got)
			}

			out.SetHardware(0) // outside off
			r.clk.Advance(sec)
			dl.SetValue(true)
			if got, want := r.ahist("1"), "60@0s 80@1s"; got != want {
				t.Fatalf("history = %q, want %q (restore the newest level, 80)", got, want)
			}
		})
	}
}

// ---- finding 1: timed dispatch keeps a wrapper's SetValue override ----

// vetoDimmer is a library type that embeds *DimmableLight and overrides
// SetValue to mediate writes: it declines every "on" and passes "off" on.
type vetoDimmer struct {
	*DimmableLight
	calls *[]bool
}

func (v vetoDimmer) SetValue(state bool) {
	*v.calls = append(*v.calls, state)
	if !state {
		v.DimmableLight.SetValue(false)
	}
}

// Timed control calls the wrapper's SetValue, once for the request and once
// for the revert, and never the embedded dimmer's internal path: the
// declined on writes nothing; the revert (to the prior off) goes through the
// wrapper, which passes it on.
func TestAutoOffConfirmReview1_TimedKeepsWrapperSetValue(t *testing.T) {
	for _, autoOff := range []int{0, 10} {
		t.Run(fmt.Sprintf("AutoOffSeconds=%d", autoOff), func(t *testing.T) {
			r := newAORig(t)
			r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
				{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: autoOff},
			}}, true)
			dl := r.device("A").(*DimmableLight)
			out := r.fd.Analog("1")
			var calls []bool
			w := vetoDimmer{DimmableLight: dl, calls: &calls}

			if err := r.sw.SetDeviceValueFor(w, true, 5*sec); err != nil {
				t.Fatal(err)
			}
			if got, want := fmt.Sprint(calls), "[true]"; got != want {
				t.Fatalf("wrapper calls = %s, want %s", got, want)
			}
			if got := out.Hardware(); got != 0 {
				t.Fatalf("output = %d, want 0 (the wrapper declined the on)", got)
			}
			r.clk.Advance(5 * sec)
			if got, want := fmt.Sprint(calls), "[true false]"; got != want {
				t.Fatalf("wrapper calls after the revert = %s, want %s", got, want)
			}
			if got := out.Hardware(); got != 0 {
				t.Fatalf("output after the revert = %d, want 0", got)
			}
		})
	}
}

// ---- finding 3: a value that is unhashable only at run time ----

// anyFieldControllable is an external, value-type, Stateful Controllable
// whose type is comparable but whose interface field may hold a slice: such
// a value panics when hashed as a map key.
type anyFieldControllable struct {
	name  string
	state *bool
	log   *[]bool
	extra any
}

func (a anyFieldControllable) SetValue(v bool)         { *a.state = v; *a.log = append(*a.log, v) }
func (a anyFieldControllable) Toggle()                 { a.SetValue(!*a.state) }
func (a anyFieldControllable) Name() string            { return a.name }
func (a anyFieldControllable) GetState() (bool, error) { return *a.state, nil }

// SetDeviceValueFor takes the name fallback for it: no panic, the write and
// the revert happen, and a replacement (off, while on) inherits the first
// request's revert target (off, the prior state) where computing its own
// (the state read now, or the opposite of off) would give on.
func TestAutoOffConfirmReview3_DynamicallyUnhashableControllable(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%v", enabled), func(t *testing.T) {
			r := newAORig(t)
			r.setup(&SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1"}}}, enabled)
			var state bool
			var writes []bool
			dev := anyFieldControllable{name: "ext", state: &state, log: &writes, extra: []int{1}}
			if err := r.sw.SetDeviceValueFor(dev, true, 5*sec); err != nil {
				t.Fatal(err)
			}
			r.clk.Advance(2 * sec)
			if err := r.sw.SetDeviceValueFor(dev, false, 5*sec); err != nil {
				t.Fatal(err)
			}
			r.clk.Advance(5 * sec)
			if got, want := fmt.Sprint(writes), "[true false false]"; got != want {
				t.Fatalf("writes = %s, want %s", got, want)
			}
		})
	}
}

// unhashableDimmerWrapper embeds *DimmableLight (so it has the auto-off
// member methods) in a value type with a slice field.
type unhashableDimmerWrapper struct {
	*DimmableLight
	tags []string
}

// Beyond the list: a wrapper that is not hashable must not reach the auto-off
// member lookup (a map keyed by member) either; it is not a member, so the
// request goes through its SetValue on the unmanaged path.
func TestAutoOffConfirmReview3_UnhashableWrapperOfMember(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
		{Name: "A", AnalogOutName: "fake|a_out|1", AutoOffSeconds: 10},
	}}, true)
	dl := r.device("A").(*DimmableLight)
	w := unhashableDimmerWrapper{DimmableLight: dl, tags: []string{"x"}}
	if err := r.sw.SetDeviceValueFor(w, true, 5*sec); err != nil {
		t.Fatal(err)
	}
	if on, _ := dl.GetState(); !on {
		t.Fatal("the request did not switch the light on")
	}
	r.clk.Advance(5 * sec)
	if on, _ := dl.GetState(); on {
		t.Fatal("the revert did not switch the light off")
	}
}

// ---- finding 4: unmanaged analog timed admission at the write boundary ----

// rangeBlockingAnalog is a custom AnalogOutput whose GetMinMax can be made to
// block: once armed, the n-th call from then on waits for the gate.
type rangeBlockingAnalog struct {
	*fakeAnalogOutput
	mu   sync.Mutex
	left int // calls until the blocking one; 0 = not armed
	gate *fakeGate
}

func (a *rangeBlockingAnalog) GetMinMax() (int, int) {
	a.mu.Lock()
	var g *fakeGate
	if a.left > 0 {
		a.left--
		if a.left == 0 {
			g = a.gate
		}
	}
	a.mu.Unlock()
	if g != nil {
		close(g.entered)
		<-g.release
	}
	return a.fakeAnalogOutput.GetMinMax()
}

// blockNthRange arms the n-th GetMinMax call from now to block.
func (a *rangeBlockingAnalog) blockNthRange(n int) *fakeGate {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.gate, a.left = newFakeGate(), n
	return a.gate
}

// The reviewer's scenario: an analog-only dimmer without an auto-off entry
// at 65. A timed off reads the prior state (level and range), reads the
// level again under cmdMu (and the range, to remember it), then reads the
// range once more to compute its target; that third range read blocks while
// the timed controller closes. The command
// returns the closure error, makes no setter call, leaves the output at 65
// and leaves the pending-level bookkeeping as it was.
func TestAutoOffConfirmReview4_UnmanagedAnalogAdmissionAtWrite(t *testing.T) {
	out := &rangeBlockingAnalog{fakeAnalogOutput: newFakeAnalogOutput("1", 0, 100, 65)}
	dl := NewDimmableLight(DimmableLightConfig{Name: "A", AnalogOutName: "x|a_out|1"}, nil, out, log.New(io.Discard))
	tc := newTimedController(log.New(io.Discard))

	dl.levelMu.Lock()
	pendingBefore := dl.pending
	dl.levelMu.Unlock()
	gate := out.blockNthRange(3) // 1: prior state; 2: readLevel remembering 65; 3: the target's range
	defer gate.Release()
	res := make(chan error, 1)
	go func() { res <- tc.SetValueFor(dl, false, 10*sec) }()
	recv(t, "range read", gate.Entered())
	tc.Close()
	gate.Release()
	if err := recv(t, "request", res); !errors.Is(err, errTimedClosed) {
		t.Fatalf("SetValueFor = %v, want errTimedClosed", err)
	}
	if n := len(out.Writes()); n != 0 {
		t.Fatalf("%d setter calls after Close, want 0", n)
	}
	if got := out.Hardware(); got != 65 {
		t.Fatalf("output = %d, want 65", got)
	}
	dl.levelMu.Lock()
	pendingAfter := dl.pending
	dl.levelMu.Unlock()
	if pendingAfter != pendingBefore {
		t.Fatalf("pending level = %+v, want unchanged %+v", pendingAfter, pendingBefore)
	}
}
