package swkit

import (
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

// AC13 through the real provider: the presence cases (unconfigured,
// configured with no deadline, deadline running) and Q11, a second member of
// a shared output reporting its own period (or none) and the shared
// remaining time.
func TestStateProviderAutoOffFields(t *testing.T) {
	r := newAORig(t)
	r.setup(&SwKit{
		Lights: []LightConfig{
			{Name: "Hall", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 60},
			{Name: "Porch", DigitalOutName: "fake|d_out|4"},
		},
		Outlets: []OutletConfig{
			{Name: "Hall socket", DigitalOutName: "fake|d_out|1"},
			{Name: "Fan", DigitalOutName: "fake|d_out|5", AutoOffSeconds: 1800},
		},
		DimmableLights: []DimmableLightConfig{
			{Name: "Strip", AnalogOutName: "fake|a_out|3", AutoOffSeconds: 30},
		},
	}, true)
	p := NewStateProvider(r.sw)

	byName := func() map[string]app.DeviceState {
		st := p.GetState()
		if !st.AutoOffRunning {
			t.Fatal("AutoOffRunning = false in an enabled instance")
		}
		m := map[string]app.DeviceState{}
		for _, d := range st.Devices {
			m[d.Name] = d
		}
		return m
	}
	want := func(d app.DeviceState, secs int, at time.Duration) {
		t.Helper()
		if d.AutoOffSeconds != secs {
			t.Errorf("%s: AutoOffSeconds = %d, want %d", d.Name, d.AutoOffSeconds, secs)
		}
		var got time.Duration = -1
		if !d.AutoOffAt.IsZero() {
			got = d.AutoOffAt.Sub(r.clk.start)
		}
		if got != at {
			t.Errorf("%s: AutoOffAt = %v, want %v (-1 = none)", d.Name, got, at)
		}
	}

	m := byName()
	want(m["Hall"], 60, -1)
	want(m["Hall socket"], 0, -1)
	want(m["Porch"], 0, -1)
	want(m["Fan"], 1800, -1)
	want(m["Strip"], 30, -1)

	// Switch on through the member without a period of its own: the shared
	// deadline uses the configured member's period, and both report it.
	r.clk.Advance(2 * sec)
	r.device("Hall socket").SetValue(true)
	r.device("Strip").SetValue(true)
	m = byName()
	want(m["Hall"], 60, 62*sec)
	want(m["Hall socket"], 0, 62*sec)
	want(m["Strip"], 30, 32*sec)
	want(m["Fan"], 1800, -1)
	want(m["Porch"], 0, -1)
	if rem := m["Hall socket"].AutoOffRemaining(r.clk.Now()); rem != 60*sec {
		t.Errorf("remaining = %v, want 60s", rem)
	}

	// Off clears the deadline; the period stays reported.
	r.device("Hall").SetValue(false)
	m = byName()
	want(m["Hall"], 60, -1)
	want(m["Hall socket"], 0, -1)
}
