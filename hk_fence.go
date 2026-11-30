package swkit

import (
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/brutella/hap/characteristic"
)

// hkFence serialises, per device, every update of the device's HomeKit
// characteristics, as far as swkit can from outside the HomeKit library.
//
// Why: in github.com/brutella/hap (v0.0.35, the latest release, and its
// master), a characteristic update stores the value under the
// characteristic's own mutex but the server's notification callback, run
// after it, reads the value again without that mutex (sendNotification reads
// c.Val). Two updates of one characteristic from different goroutines (a
// HomeKit remote write and a driver state callback, a forced Sync, or an
// auto-off expiry reported through that callback) therefore race on the
// value. swkit cannot change that read; it can only make sure no two updates
// of one device's characteristics overlap:
//
//   - local updates (driver state callbacks, Sync, InitHk) run inside local,
//     which holds the fence around the characteristic's SetValue only, never
//     across a driver call;
//   - a remote write runs the device command first, outside the fence (the
//     command may make a driver call that reports back through a state
//     callback, which then takes the fence itself), and takes the fence just
//     before the library stores the value (SetValueRequestFunc runs right
//     before that). A callback registered after the server's own
//     notification callback (arm) releases it once that notification has
//     read the value.
//
// The fence is a leaf: nothing is called under it except the library's
// characteristic update and notification (which can write to a HomeKit
// connection). Until arm runs (no HomeKit server built), remote writes do
// not take it, since nothing would release it.
type hkFence struct {
	mu    sync.Mutex
	armed atomic.Bool
}

// local runs a local characteristic update inside the fence.
func (f *hkFence) local(update func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	update()
}

// remote makes cmd the handler of remote writes to c, in place of
// OnValueRemoteUpdate. cmd gets the new value as the library converted it
// (bool, int or float64 by the characteristic's format). It runs before the
// library stores the value, and only when the value changes, as
// OnValueRemoteUpdate's handler did.
func (f *hkFence) remote(c *characteristic.C, cmd func(v any)) {
	c.SetValueRequestFunc = func(v any, _ *http.Request) (any, int) {
		cmd(v)
		if f.armed.Load() {
			f.mu.Lock() // released by the callback arm registered
		}
		return nil, 0
	}
}

// arm registers, on each of cs, a callback that releases the fence after a
// remote write, and from then on remote writes take it. It must run after
// the HomeKit server registered its notification callbacks (hap.NewServer),
// so the release runs after the notification read the value, and before the
// server serves any request. Arming twice is a no-op.
func (f *hkFence) arm(cs ...*characteristic.C) {
	if f.armed.Load() {
		return
	}
	for _, c := range cs {
		c.OnCValueUpdate(func(_ *characteristic.C, _, _ any, req *http.Request) {
			if req != nil {
				f.mu.Unlock()
			}
		})
	}
	f.armed.Store(true)
}

// hkFenced is a HomeKit thing whose characteristic updates go through an
// hkFence; StartHomeKit arms it after building the server.
type hkFenced interface {
	armHkFence()
}
