package swkit

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	drivers "github.com/hubertat/swkit/drivers"
)

// AC1 (no period), CHG-001 full review finding 1: HomeKit started, stopped
// and started again on the same configured instance with no auto-off period
// keeps processing remote writes and local updates after the restart. Each
// HomeKit call is bounded, so an update left blocked fails the test instead
// of hanging it.
func TestHomeKitRestartSameInstanceNoAutoOff(t *testing.T) {
	sw := &SwKit{
		Name:        "t",
		HkPin:       "12344321",
		HkDirectory: t.TempDir(),
		HkAddress:   "127.0.0.1:0",
		FakeDriver:  &drivers.MockIoDriver{},
		Lights:      []LightConfig{{Name: "L", DigitalOutName: "mock_driver|d_out|1"}},
		Outlets:     []OutletConfig{{Name: "O", DigitalOutName: "mock_driver|d_out|2"}},
		DimmableLights: []DimmableLightConfig{
			{Name: "D", DigitalOutName: "mock_driver|d_out|3", AnalogOutName: "mock_driver|a_out|3"},
		},
	}
	sw.EnableAutoOff() // as the daemon does; no device has a period
	if err := sw.Setup(context.Background(), log.New(nil)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer sw.Close()

	bounded := func(what string, f func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { defer close(done); f() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s blocked", what)
		}
	}
	start := func() (func(), <-chan error) {
		t.Helper()
		cancel, errCh, err := sw.StartHomeKit(context.Background(), "test")
		if err != nil {
			t.Fatalf("StartHomeKit: %v", err)
		}
		return cancel, errCh
	}
	stop := func(cancel func(), errCh <-chan error) {
		t.Helper()
		cancel()
		select {
		case err := <-errCh:
			if err != nil && !errors.Is(err, http.ErrServerClosed) {
				t.Fatalf("HomeKit server: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("HomeKit server did not stop")
		}
	}
	li, ou, dl := sw.lights[0], sw.outlets[0], sw.dimmableLights[0]
	exercise := func(round string, level int) {
		t.Helper()
		for _, on := range []bool{true, false, true, false} {
			bounded(round+": light remote write", func() { li.hk.Lightbulb.On.SetValueRequest(on, remoteReq()) })
			bounded(round+": outlet remote write", func() { ou.hk.Outlet.On.SetValueRequest(on, remoteReq()) })
			bounded(round+": dimmer remote write", func() { dl.hk.Lightbulb.On.SetValueRequest(on, remoteReq()) })
			for name, d := range map[string]interface{ GetState() (bool, error) }{"L": li, "O": ou, "D": dl} {
				if got, err := d.GetState(); err != nil || got != on {
					t.Fatalf("%s: %s state = %v, %v after remote write %v", round, name, got, err, on)
				}
			}
		}
		// A different level each round: HAP does not call the handler for a
		// write of the characteristic's current value.
		bounded(round+": dimmer brightness remote write", func() { dl.brightness.SetValueRequest(level, remoteReq()) })
		if got, err := dl.briOut.GetState(); err != nil || got != level {
			t.Fatalf("%s: dimmer analog output = %d, %v after Brightness %d, want %d", round, got, err, level, level)
		}
		// Local updates (forced Sync writes the characteristics) after the
		// remote writes.
		if err := sw.lights[0].output.Set(true); err != nil {
			t.Fatal(err)
		}
		bounded(round+": light sync", func() { _ = li.Sync(true) })
		if !li.hk.Lightbulb.On.Value() {
			t.Fatalf("%s: HomeKit On not updated by Sync", round)
		}
		bounded(round+": light remote write after sync", func() { li.hk.Lightbulb.On.SetValueRequest(false, remoteReq()) })
		bounded(round+": outlet sync", func() { _ = ou.Sync(true) })
		bounded(round+": dimmer sync", func() { _ = dl.Sync(true) })
		if _, ok := sw.AutoOffDeadline("L"); ok {
			t.Fatalf("%s: a device without a period got a deadline", round)
		}
	}

	cancel, errCh := start()
	exercise("first start", 40)
	stop(cancel, errCh)

	cancel, errCh = start()
	exercise("second start", 70)
	stop(cancel, errCh)
}
