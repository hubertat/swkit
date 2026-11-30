package swkit

import (
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/charmbracelet/log"
)

// timedController schedules automatic reverts for Controllable devices: it sets
// a device to a target state now and restores its prior state after a duration.
// It is owned by SwKit (one per instance) rather than per-device, so the
// timer/cleanup logic is not duplicated across device types and composes with
// future orchestration (e.g. Scenes).
//
// Two paths (CHG-001):
//
//   - A member device of an enabled auto-off controller (managed): every
//     operation runs inside the entry's slot and its revert is kept on the
//     entry (keyed by the entry, not the device), so an auto-off expiry can
//     remove it and members of one output share it. See setValueForManaged.
//   - Every other device, and every device when auto-off is not enabled:
//     bookkeeping keyed by the device object, as before. A per-device mutex
//     orders two timed requests for one device from prior-state capture
//     through the write to revert registration; it is not held across other
//     devices' driver calls.
//
// mu only guards the maps and the closed flag; it is never held across a
// device call. Lock order: see auto_off.go.
type timedController struct {
	mu      sync.Mutex
	pending map[any]*pendingRevert // unmanaged devices, by timedKey
	devMu   map[any]*sync.Mutex    // per-device ordering (unmanaged), by timedKey
	closed  bool
	token   uint64 // unmanaged revert tokens
	logger  *log.Logger

	// autoOff is the instance's auto-off controller (nil = none). Set by
	// Setup before any device can be reached.
	autoOff *autoOffController

	// afterFunc schedules f to run after d and returns a cancel func. Defaults
	// to time.AfterFunc; overridden in tests for deterministic firing.
	afterFunc func(d time.Duration, f func()) (cancel func())

	// testHookBeforeRegister, when set, runs after the write result is
	// published and before the revert is registered.
	testHookBeforeRegister func()
	// testHookBeforeDeviceLock, when set, runs in the unmanaged path just
	// before the per-device lock is taken.
	testHookBeforeDeviceLock func()
	// testHookBeforeRevertDispatch, when set, runs in an unmanaged revert
	// after it consumed its token and before it dispatches the write.
	testHookBeforeRevertDispatch func()
}

// errTimedClosed is returned by a timed request on a device without an
// auto-off entry once the instance's timed control is closed (instance being
// torn down): nothing was read or written.
var errTimedClosed = errors.New("timed control: instance closing, request refused")

type pendingRevert struct {
	cancel   func()
	revertTo bool
	token    uint64
	dev      Controllable // the device that created it (managed: the member to write through)
}

func newTimedController(logger *log.Logger) *timedController {
	return &timedController{
		pending: make(map[any]*pendingRevert),
		devMu:   make(map[any]*sync.Mutex),
		logger:  logger,
		afterFunc: func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		},
	}
}

// SetValueFor sets dev to state immediately and schedules a revert after d.
// Re-triggering before expiry resets the timer while preserving the
// originally captured revert target, so a chain of overrides still restores
// the true prior state.
//
// For an unmanaged device the revert target is the device's prior state (if
// it implements Stateful and can be read), otherwise the logical opposite of
// state. For a managed device it is the entry's effective power state; when
// that is unknown SetValueFor returns an error without writing. A managed
// write that is refused (controller closed) or rejected by the driver
// returns its error and registers no revert, leaving any earlier one as it
// was.
func (tc *timedController) SetValueFor(dev Controllable, state bool, d time.Duration) error {
	if e, m := tc.autoOff.managedDevice(dev); e != nil {
		return tc.setValueForManaged(e, m, dev, state, d)
	}
	return tc.setValueForDevice(dev, state, d)
}

func (tc *timedController) setValueForManaged(e *autoOffEntry, m autoOffMember, dev Controllable, state bool, d time.Duration) error {
	c := tc.autoOff
	name := dev.Name()
	return c.withSlot(e, func() error {
		var revertTo bool
		if prev := c.pendingRevertOf(e); prev != nil {
			revertTo = prev.revertTo // preserve the original prior state
		} else {
			on, err := c.effectiveStateLocked(e, m)
			if err != nil {
				return fmt.Errorf("timed control: prior state of %s unknown: %w", name, err)
			}
			revertTo = on
		}
		if err := c.commandLocked(e, m, state); err != nil {
			return err
		}
		if hook := tc.testHookBeforeRegister; hook != nil {
			hook()
		}
		if !c.registerRevert(tc, e, dev, revertTo, d) {
			// The write landed but the instance closed before the revert
			// could be registered: the device stays as written.
			tc.logger.Warn("timed control: instance closing, write applied but no revert registered", "device", name, "state", state, "revertTo", revertTo)
			return nil
		}
		tc.logger.Debug("timed control scheduled", "device", name, "state", state, "duration", d, "revertTo", revertTo)
		return nil
	})
}

// fireManagedRevert is the timer callback of a managed revert: inside the
// slot, it writes only if its token is still the registered one (an expiry
// or a newer set_for removes or replaces it).
func (tc *timedController) fireManagedRevert(e *autoOffEntry, token uint64) {
	c := tc.autoOff
	err := c.withSlot(e, func() error {
		r := c.takeRevert(e, token)
		if r == nil {
			return nil
		}
		m, _ := r.dev.(autoOffMember)
		tc.logger.Debug("timed control reverting", "device", r.dev.Name(), "revertTo", r.revertTo)
		return c.commandLocked(e, m, r.revertTo)
	})
	if err != nil && !errors.Is(err, errAutoOffClosed) {
		tc.logger.Warn("timed control revert failed", "output", e.output, "err", err)
	}
}

// timedNameKey is the bookkeeping key of a device whose dynamic type cannot
// be a map key (see timedKey).
type timedNameKey struct{ name string }

// timedKey is the key of dev's unmanaged bookkeeping: the device itself (its
// object identity for the built-in pointer devices, so two devices with the
// same name stay apart), or, for a Controllable value that cannot be hashed
// (an external value type holding a slice or map, directly or in an
// interface field), its name, as timed control keyed every device before
// CHG-001. Comparability is checked on the value, not only its type: a
// struct whose interface field holds a slice has a comparable type and
// still panics as a map key. A request computes the key once and its revert
// reuses it.
func timedKey(dev Controllable) any {
	if v := reflect.ValueOf(dev); v.IsValid() && !v.Comparable() {
		return timedNameKey{dev.Name()}
	}
	return dev
}

// deviceLock returns the ordering mutex of the device with bookkeeping key
// key (timedKey).
func (tc *timedController) deviceLock(key any) *sync.Mutex {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	m, ok := tc.devMu[key]
	if !ok {
		m = &sync.Mutex{}
		tc.devMu[key] = m
	}
	return m
}

// admitOpen is the admission check of an unmanaged timed write: refused
// with errTimedClosed once Close ran. It takes tc.mu only briefly.
func (tc *timedController) admitOpen() error {
	if tc.isClosed() {
		return errTimedClosed
	}
	return nil
}

// dispatch writes state to an unmanaged device for timed control. The
// built-in DimmableLight can wait (cmdMu) or read before its setter, so for
// it the admission check is pushed down to the write boundary
// (setValueAdmitted). The switch is on the concrete type on purpose: a
// library type that embeds *DimmableLight and overrides SetValue must get
// its own SetValue, not the embedded dimmer's promoted internals.
func (tc *timedController) dispatch(dev Controllable, state bool) error {
	if dl, ok := dev.(*DimmableLight); ok {
		return dl.setValueAdmitted(state, tc.admitOpen)
	}
	if err := tc.admitOpen(); err != nil {
		return err
	}
	dev.SetValue(state)
	return nil
}

// isClosed reports the closed flag.
func (tc *timedController) isClosed() bool {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	return tc.closed
}

// setValueForDevice is SetValueFor on a device without an auto-off entry. A
// request is admitted only while the timed controller is open: it checks
// closed right after taking the per-device lock (a request queued behind
// another one finds the instance closed and does nothing) and again after
// capturing the prior state, immediately before the write. A write already
// in the device when Close runs completes, but registers no revert.
func (tc *timedController) setValueForDevice(dev Controllable, state bool, d time.Duration) error {
	name := dev.Name()
	key := timedKey(dev)
	dm := tc.deviceLock(key)
	if hook := tc.testHookBeforeDeviceLock; hook != nil {
		hook()
	}
	dm.Lock()
	defer dm.Unlock()

	revertTo := !state
	tc.mu.Lock()
	if tc.closed {
		tc.mu.Unlock()
		return errTimedClosed
	}
	existing, replacing := tc.pending[key]
	if replacing {
		revertTo = existing.revertTo // preserve the original prior state
	}
	tc.mu.Unlock()
	if !replacing {
		if sf, ok := dev.(Stateful); ok {
			if prior, err := sf.GetState(); err == nil {
				revertTo = prior
			} else {
				tc.logger.Debug("timed control could not read prior state, using opposite", "device", name, "err", err)
			}
		}
	}
	if err := tc.dispatch(dev, state); err != nil {
		return err
	}

	if hook := tc.testHookBeforeRegister; hook != nil {
		hook()
	}

	tc.mu.Lock()
	if tc.closed {
		tc.mu.Unlock()
		tc.logger.Debug("timed control: closed, no revert registered", "device", name)
		return nil
	}
	if p, ok := tc.pending[key]; ok {
		p.cancel()
	}
	tc.token++
	token := tc.token
	cancel := tc.afterFunc(d, func() { tc.fireDeviceRevert(dev, key, token) })
	tc.pending[key] = &pendingRevert{cancel: cancel, revertTo: revertTo, token: token, dev: dev}
	tc.mu.Unlock()

	tc.logger.Debug("timed control scheduled", "device", name, "state", state, "duration", d, "revertTo", revertTo)
	return nil
}

// fireDeviceRevert is the timer callback of an unmanaged revert; key is the
// bookkeeping key its request computed.
func (tc *timedController) fireDeviceRevert(dev Controllable, key any, token uint64) {
	dm := tc.deviceLock(key)
	dm.Lock()
	defer dm.Unlock()

	tc.mu.Lock()
	p, ok := tc.pending[key]
	if !ok || p.token != token {
		tc.mu.Unlock()
		return
	}
	delete(tc.pending, key)
	tc.mu.Unlock()

	if hook := tc.testHookBeforeRevertDispatch; hook != nil {
		hook()
	}
	// A revert that consumed its token and has not dispatched yet respects
	// closure as well, up to the device's setter (dispatch).
	tc.logger.Debug("timed control reverting", "device", dev.Name(), "revertTo", p.revertTo)
	if err := tc.dispatch(dev, p.revertTo); err != nil {
		tc.logger.Debug("timed control: closed, revert not dispatched", "device", dev.Name())
	}
}

// Close cancels all pending reverts without firing them; nothing is
// registered afterwards.
func (tc *timedController) Close() {
	tc.mu.Lock()
	tc.closed = true
	for key, p := range tc.pending {
		p.cancel()
		delete(tc.pending, key)
	}
	ac := tc.autoOff
	tc.mu.Unlock()
	ac.cancelReverts()
}
