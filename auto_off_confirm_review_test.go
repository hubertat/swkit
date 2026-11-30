package swkit

import (
	"fmt"
	"testing"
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
