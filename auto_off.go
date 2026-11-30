package swkit

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	drivers "github.com/hubertat/swkit/drivers"
)

// Auto off (CHG-001): a switchable device with AutoOffSeconds > 0 is switched
// off that long after it was switched on, by a swkit command or from outside
// (wall switch, another controller), as observed by reading its output.
//
// The design is level-based: a managed output that is on has a deadline; one
// that is off has none. There is no "off pending" or retry state.
//
// One autoOffEntry exists per power output (the digital output, or the
// analog output of an analog-only light) used by at least one device with a
// period. Every device on that output is a member, and every power write of a
// member goes through the entry; the entry's period is the shortest positive
// period of its members.
//
// Lock order (hard rule):
//
//	timedController device lock (unmanaged path) → Scene.applyMu →
//	autoOffEntry.slot → DimmableLight.cmdMu → leaves
//	leaves: autoOffController.mu → timedController.mu
//
// entry.slot serialises everything that writes power to the output or
// changes its timer (commands, expiry, timed-control operations, touch).
// The per-device timed lock of the unmanaged path is held across that
// device's SetValue: for a Light or Outlet that is a plain driver write (no
// slot, it is not a member), but for a scene it is Scene.SetValue, which
// holds the scene's applyMu and, through the step devices' commands, takes
// their slots and makes their driver calls. Locks on the left are therefore
// held across driver calls and across slots; the reverse never happens: a
// slot holder only calls the member's raw output methods (powerWrite,
// rawPowerState, rawLevel, writeLevel, rememberLevel, restoreLevel) and the
// controller's own leaves, never a device's or scene's command path, a
// timedController device lock or applyMu, so there is no cycle. Within the
// slot, a driver call holds no lock other than the slot (and those to its
// left). The cmdMu of an analog-only member is replaced by its slot and is
// never taken under it.
//
// autoOffController.mu and timedController.mu are leaves: held only for
// short state changes, never across a driver call or while waiting for a
// slot, and nothing is logged under them. The single nesting of the two
// leaves is revert registration, which reads timedController.closed under
// autoOffController.mu (registerRevert); timedController.mu is never held
// while taking autoOffController.mu.

const (
	// autoOffTrust is how long swkit trusts its own last accepted write to
	// an output over driver readings (Q10); see autoOffTrustWindowFor.
	autoOffTrust = 30 * time.Second
	// autoOffObserveEvery is the pause between two observation passes of a
	// driver's reader.
	autoOffObserveEvery = 500 * time.Millisecond
	// autoOffCloseWait bounds how long Close waits for driver calls that
	// are counted in flight (Q13).
	autoOffCloseWait = 10 * time.Second
	// autoOffMaxRetry caps the retry delay after a rejected expiry write.
	autoOffMaxRetry = 60 * time.Second
	// autoOffWarnEvery rate-limits the Warn for rejected expiry writes.
	autoOffWarnEvery = 10 * time.Minute
)

// errAutoOffClosed is returned for an operation refused because the
// controller is closed (instance being torn down). Nothing was read or
// written; the provider reports it as a failed control result.
var errAutoOffClosed = errors.New("auto-off: controller closed, command refused")

// errAutoOffSuperseded is returned by an expiry whose deadline was cleared or
// replaced before it was admitted; it wrote nothing.
var errAutoOffSuperseded = errors.New("auto-off: expiry superseded")

// autoOffMember is what the controller needs from a member device. Only the
// controller calls these.
type autoOffMember interface {
	Name() string
	// powerWrite writes the power state to the device's power output and
	// returns the driver error (today's SetValue body, without the routing).
	// Not used for analog-only members, whose power writes are level writes.
	powerWrite(on bool) error
	// rawPowerState is the driver's own reading of the power output; for an
	// analog-only light, whether the raw analog level (not readLevel) is
	// above the minimum.
	rawPowerState() (bool, error)
}

// autoOffLevelMember is a member whose power output is an analog level (an
// analog-only DimmableLight). Its power writes are level writes.
type autoOffLevelMember interface {
	autoOffMember
	// rawLevel is the driver's raw native level (no pending-level logic).
	rawLevel() (int, error)
	// levelRange is the analog output's native (min, max).
	levelRange() (min, max int)
	// writeLevel writes a native level, with the device's own bookkeeping
	// (its pending level, and with remember the level to restore); it
	// returns the driver error.
	writeLevel(native int, remember bool) error
	// restoreLevel is the native level a switch-on writes.
	restoreLevel() int
	// rememberLevel records native as the level to restore, if it is above
	// the minimum.
	rememberLevel(native int)
}

// autoOffMemberSpec describes one switchable device for setEntries. Setup
// passes one per Light, ColorLight, DimmableLight and Outlet, configured or
// not, so that every device on a managed output becomes a member.
type autoOffMemberSpec struct {
	Member autoOffMember
	// Period is the device's own AutoOffSeconds; 0 = none.
	Period time.Duration
	// PowerOutput is the canonical String() of the power output (digital
	// output, or the analog output of an analog-only light).
	PowerOutput string
	// Driver groups entries for observation: one reader per driver.
	Driver string
	// TrustWindow is the trust window for writes to the power output
	// (autoOffTrustWindowFor its driver); 0 means autoOffTrust.
	TrustWindow time.Duration
	// AnalogOnly marks an analog-only light: Member implements
	// autoOffLevelMember and its level is the power.
	AnalogOnly bool
	// LevelOutput is the String() of a separate brightness output (a
	// DimmableLight with a digital power output), "" if none. Used only to
	// warn about an analog output that is brightness for one device and
	// power for another (Q11).
	LevelOutput string
}

// autoOffTrustWindowFor returns the trust window for writes to an output of
// drv (Q10): 30 s, or for Wago max(30 s, 2 × poll interval), since Wago
// reports a write only at its next poll.
func autoOffTrustWindowFor(drv drivers.IoDriver) time.Duration {
	if w, ok := drv.(*drivers.WagoIO); ok && w != nil {
		if poll := 2 * time.Duration(w.PollIntervalMs) * time.Millisecond; poll > autoOffTrust {
			return poll
		}
	}
	return autoOffTrust
}

type autoOffWriteKind int

const (
	autoOffCommand autoOffWriteKind = iota
	autoOffExpiry
)

// autoOffEntry is the auto-off state of one power output.
type autoOffEntry struct {
	output  string
	driver  string
	period  time.Duration
	trust   time.Duration
	members []autoOffMember
	analog  bool
	min     int // analog only
	max     int // analog only

	// slot serialises everything that writes power to the output or changes
	// its timer. Held across driver calls; see the lock order above.
	slot sync.Mutex

	// Guarded by autoOffController.mu.
	deadline    time.Time // zero = none
	timerGen    uint64    // changes whenever deadline is set or cleared
	timerCancel func()
	writing     bool   // a power write is inside the driver
	writeSeq    uint64 // bumped at the start and end of every power write
	trustSet    bool
	trustValue  bool      // last accepted write (on/off)
	trustUntil  time.Time // end of its trust window
	pending     pendingLevel
	revert      *pendingRevert // timed control revert of a member (keyed by entry)
	warnedAt    time.Time
	warned      bool
}

// autoOffController owns the entries of one SwKit instance.
type autoOffController struct {
	logger *log.Logger
	// enabled is fixed at construction: only the daemon enables auto-off
	// (Q12). A controller that is not enabled holds the configured periods
	// for display only; it manages nothing and never arms a timer.
	enabled bool

	// now and afterFunc are injectable for tests. afterFunc schedules f
	// after d and returns a cancel func; it must not run f synchronously.
	now       func() time.Time
	afterFunc func(d time.Duration, f func()) (cancel func())

	mu       sync.Mutex
	closed   bool
	started  bool
	entries  []*autoOffEntry
	byMember map[autoOffMember]*autoOffEntry
	periods  map[autoOffMember]time.Duration
	inflight int           // slot holders and admitted reads
	drained  chan struct{} // closed when inflight drops to 0 after Close
	// closeDone is closed when the first Close has finished its bounded
	// drain; later Close calls wait on it.
	closeDone chan struct{}
	stopRead  context.CancelFunc
	token     uint64 // revert tokens

	// testHookAfterRead, when set, runs in observe after the driver read
	// returned and before its result is applied.
	testHookAfterRead func(e *autoOffEntry)
}

func newAutoOffController(logger *log.Logger, enabled bool) *autoOffController {
	return &autoOffController{
		logger:   logger,
		enabled:  enabled,
		now:      time.Now,
		byMember: map[autoOffMember]*autoOffEntry{},
		periods:  map[autoOffMember]time.Duration{},
		afterFunc: func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		},
	}
}

// Enabled reports whether auto-off timers run in this instance.
func (c *autoOffController) Enabled() bool {
	return c != nil && c.enabled
}

// setEntries builds one entry per power output that has at least one member
// with a period, and records each device's own period for display. It is
// called once by Setup, before any device can be commanded, and returns the
// warnings Setup logs (shared outputs, mixed-role analog outputs; Q11).
func (c *autoOffController) setEntries(specs []autoOffMemberSpec) (warnings []string) {
	byOutput := map[string][]autoOffMemberSpec{}
	var order []string
	for _, s := range specs {
		if _, ok := byOutput[s.PowerOutput]; !ok {
			order = append(order, s.PowerOutput)
		}
		byOutput[s.PowerOutput] = append(byOutput[s.PowerOutput], s)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range specs {
		if s.Period > 0 {
			c.periods[s.Member] = s.Period
		}
	}
	analogPower := map[string]*autoOffEntry{}
	for _, out := range order {
		group := byOutput[out]
		var period time.Duration
		for _, s := range group {
			if s.Period > 0 && (period == 0 || s.Period < period) {
				period = s.Period
			}
		}
		if period == 0 {
			continue
		}
		e := &autoOffEntry{
			output: out,
			driver: group[0].Driver,
			period: period,
			trust:  autoOffTrust,
			analog: group[0].AnalogOnly,
		}
		var names []string
		for _, s := range group {
			if s.TrustWindow > e.trust {
				e.trust = s.TrustWindow
			}
			e.members = append(e.members, s.Member)
			c.byMember[s.Member] = e
			names = append(names, s.Member.Name())
		}
		if e.analog {
			lm := group[0].Member.(autoOffLevelMember)
			e.min, e.max = lm.levelRange()
			analogPower[out] = e
		}
		c.entries = append(c.entries, e)
		if len(group) > 1 {
			warnings = append(warnings, fmt.Sprintf(
				"auto-off: output %s is shared by %s; they share one timer with the shortest period (%s)",
				out, strings.Join(names, ", "), period))
		}
	}
	for _, s := range specs {
		if s.LevelOutput == "" {
			continue
		}
		if e, ok := analogPower[s.LevelOutput]; ok {
			var names []string
			for _, m := range e.members {
				names = append(names, m.Name())
			}
			warnings = append(warnings, fmt.Sprintf(
				"auto-off: analog output %s is brightness for %s and power for %s; not supported with auto-off, brightness writes through %s are seen only by reading",
				s.LevelOutput, s.Member.Name(), strings.Join(names, ", "), s.Member.Name()))
		}
	}
	return warnings
}

// managed returns m's entry when the controller is enabled and m is a member,
// else nil: the device then behaves exactly as without auto-off.
func (c *autoOffController) managed(m autoOffMember) *autoOffEntry {
	if c == nil || !c.enabled || m == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.byMember[m]
}

// managedDevice is managed for a Controllable (nil when it is not a member).
func (c *autoOffController) managedDevice(dev Controllable) (*autoOffEntry, autoOffMember) {
	m, ok := dev.(autoOffMember)
	if !ok {
		return nil, nil
	}
	if e := c.managed(m); e != nil {
		return e, m
	}
	return nil, nil
}

// periodOf is the device's own configured period (0 = none), for display,
// whether or not the controller is enabled.
func (c *autoOffController) periodOf(m autoOffMember) time.Duration {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.periods[m]
}

// deadlineOf is the running deadline of the device's power output, if any.
func (c *autoOffController) deadlineOf(m autoOffMember) (time.Time, bool) {
	if c == nil {
		return time.Time{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.byMember[m]
	if e == nil || e.deadline.IsZero() {
		return time.Time{}, false
	}
	return e.deadline, true
}

// ---- in-flight accounting ----

// admitLocked counts one operation in flight, or refuses it on a closed
// controller. Callers hold c.mu.
func (c *autoOffController) admitLocked() error {
	if c.closed {
		return errAutoOffClosed
	}
	c.inflight++
	return nil
}

func (c *autoOffController) doneLocked() {
	c.inflight--
	if c.inflight == 0 && c.drained != nil {
		close(c.drained)
		c.drained = nil
	}
}

func (c *autoOffController) done() {
	c.mu.Lock()
	c.doneLocked()
	c.mu.Unlock()
}

// withSlot takes e's slot, checks closed and counts the holder in flight
// until it releases the slot (so its reads are inside Close's bounded drain
// as well), then runs fn. On a closed controller fn is not run and
// errAutoOffClosed is returned: no driver call, read or write.
func (c *autoOffController) withSlot(e *autoOffEntry, fn func() error) error {
	e.slot.Lock()
	defer e.slot.Unlock()
	c.mu.Lock()
	err := c.admitLocked()
	c.mu.Unlock()
	if err != nil {
		return err
	}
	defer c.done()
	return fn()
}

// ---- deadline and trust (c.mu held) ----

func (c *autoOffController) setDeadlineLocked(e *autoOffEntry, at time.Time) {
	if e.timerCancel != nil {
		e.timerCancel()
	}
	e.timerGen++
	gen := e.timerGen
	e.deadline = at
	e.timerCancel = c.afterFunc(at.Sub(c.now()), func() { c.expire(e, gen) })
}

func (c *autoOffController) clearDeadlineLocked(e *autoOffEntry) {
	if e.timerCancel != nil {
		e.timerCancel()
		e.timerCancel = nil
	}
	if !e.deadline.IsZero() {
		e.timerGen++
		e.deadline = time.Time{}
	}
}

func (c *autoOffController) dropRevertLocked(e *autoOffEntry) {
	if e.revert != nil {
		e.revert.cancel()
		e.revert = nil
	}
}

// trustedLocked reports the trusted value when inside the trust window of
// the last accepted write.
func (c *autoOffController) trustedLocked(e *autoOffEntry) (value, ok bool) {
	if e.trustSet && c.now().Before(e.trustUntil) {
		return e.trustValue, true
	}
	return false, false
}

// ---- the power write core (slot held) ----

// powerWriteLocked is the shared power write. The caller holds e.slot.
// level is the native level for an analog entry (nil for digital); on is the
// power state the write establishes. For an expiry, gen is the timerGen the
// timer was created for.
func (c *autoOffController) powerWriteLocked(e *autoOffEntry, kind autoOffWriteKind, gen uint64, on bool, level *int, write func() error) error {
	// 1. Admission.
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errAutoOffClosed
	}
	if kind == autoOffExpiry && (e.deadline.IsZero() || e.timerGen != gen) {
		c.mu.Unlock()
		return errAutoOffSuperseded
	}
	e.writing = true
	e.writeSeq++
	prevPending := e.pending
	if level != nil {
		e.pending = pendingLevel{active: true, level: *level, at: c.now()}
	}
	c.inflight++
	c.mu.Unlock()

	// 2. The driver write, outside the controller mutex.
	err := write()

	// 3. Result, published together with the timer change.
	c.mu.Lock()
	e.writing = false
	e.writeSeq++
	c.doneLocked()
	now := c.now()
	if level != nil {
		if err != nil {
			e.pending = prevPending
		} else if e.pending.active && e.pending.level == *level {
			e.pending.at = now // the confirmation window starts when the write lands
		}
	}
	if c.closed {
		c.mu.Unlock()
		return err
	}
	var warn bool
	var retry time.Duration
	switch {
	case err == nil && on:
		c.setDeadlineLocked(e, now.Add(e.period))
		e.trustSet, e.trustValue, e.trustUntil = true, true, now.Add(e.trust)
	case err == nil:
		c.clearDeadlineLocked(e)
		if kind == autoOffExpiry {
			c.dropRevertLocked(e)
		}
		e.trustSet, e.trustValue, e.trustUntil = true, false, now.Add(e.trust)
	case kind == autoOffCommand:
		// Rejected command: deadline and trust unchanged.
	default:
		// Rejected expiry: try again; any pending timed revert is kept.
		retry = min(e.period, autoOffMaxRetry)
		c.setDeadlineLocked(e, now.Add(retry))
		if !e.warned || now.Sub(e.warnedAt) >= autoOffWarnEvery {
			warn = true
			e.warned, e.warnedAt = true, now
		}
	}
	c.mu.Unlock()

	if warn {
		c.logger.Warn("auto-off could not switch off, will retry", "output", e.output, "retryIn", retry, "err", err)
	} else if err != nil && kind == autoOffExpiry {
		c.logger.Debug("auto-off could not switch off, will retry", "output", e.output, "retryIn", retry, "err", err)
	}
	return err
}

// noopOnLocked publishes an accepted analog-only "on" that wrote nothing
// because the light is already on: the deadline is renewed, trust is
// unchanged (nothing was written, so no later reading is kept out). writeSeq
// is bumped all the same, so a reading whose read started before this
// decision (and may have sampled "off") cannot clear the fresh deadline.
func (c *autoOffController) noopOnLocked(e *autoOffEntry) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errAutoOffClosed
	}
	e.writeSeq++
	c.setDeadlineLocked(e, c.now().Add(e.period))
	return nil
}

// levelWriteLocked is a power write of a native level on an analog entry.
func (c *autoOffController) levelWriteLocked(e *autoOffEntry, lm autoOffLevelMember, kind autoOffWriteKind, gen uint64, native int, remember bool) error {
	on := native > e.min
	return c.powerWriteLocked(e, kind, gen, on, &native, func() error { return lm.writeLevel(native, remember) })
}

// effectiveLevelLocked is an analog entry's current level for decisions
// taken under the slot: the minimum inside the trust window of an accepted
// off, else the raw reading with the entry's pending level applied (the last
// level written through any member, until the driver reads it back or
// analogPendingTimeout passes).
func (c *autoOffController) effectiveLevelLocked(e *autoOffEntry, lm autoOffLevelMember) (int, error) {
	c.mu.Lock()
	v, ok := c.trustedLocked(e)
	c.mu.Unlock()
	if ok && !v {
		return e.min, nil
	}
	raw, err := lm.rawLevel()
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.applyPendingLocked(e, raw), nil
}

func (c *autoOffController) applyPendingLocked(e *autoOffEntry, raw int) int {
	if !e.pending.active {
		return raw
	}
	if raw == e.pending.level || c.now().Sub(e.pending.at) >= analogPendingTimeout {
		e.pending.active = false
		return raw
	}
	return e.pending.level
}

// analogOnWritesLocked decides whether an analog-only "on" must be written
// (R8-F2), and returns the current level when it is already on:
//  1. inside the trust window of an accepted off: write;
//  2. otherwise a failed driver read: write;
//  3. otherwise the entry's pending level decides while it is pending;
//  4. otherwise the driver reading decides.
//
// A trusted on is not evidence.
func (c *autoOffController) analogOnWritesLocked(e *autoOffEntry, lm autoOffLevelMember) (write bool, current int) {
	c.mu.Lock()
	v, ok := c.trustedLocked(e)
	c.mu.Unlock()
	if ok && !v {
		return true, 0
	}
	raw, err := lm.rawLevel()
	if err != nil {
		return true, 0
	}
	c.mu.Lock()
	current = c.applyPendingLocked(e, raw)
	c.mu.Unlock()
	return current <= e.min, current
}

// commandLocked is a power command (SetValue) of member m. The caller holds
// e.slot and is counted in flight.
func (c *autoOffController) commandLocked(e *autoOffEntry, m autoOffMember, on bool) error {
	if !e.analog {
		return c.powerWriteLocked(e, autoOffCommand, 0, on, nil, func() error { return m.powerWrite(on) })
	}
	lm := m.(autoOffLevelMember)
	if on {
		write, current := c.analogOnWritesLocked(e, lm)
		if !write {
			lm.rememberLevel(current)
			return c.noopOnLocked(e)
		}
		// Admission is checked again in powerWriteLocked, after the read.
		return c.levelWriteLocked(e, lm, autoOffCommand, 0, lm.restoreLevel(), false)
	}
	// Off remembers the current level first, as SetValue(false) does.
	if cur, err := c.effectiveLevelLocked(e, lm); err == nil {
		lm.rememberLevel(cur)
	}
	return c.levelWriteLocked(e, lm, autoOffCommand, 0, e.min, false)
}

// effectiveStateLocked is the entry's power state for decisions under the
// slot (Toggle direction, timed-control prior state): the trusted value
// inside the trust window, the raw reading otherwise; a read error there
// means "unknown".
func (c *autoOffController) effectiveStateLocked(e *autoOffEntry, m autoOffMember) (bool, error) {
	c.mu.Lock()
	v, ok := c.trustedLocked(e)
	c.mu.Unlock()
	if ok {
		return v, nil
	}
	return m.rawPowerState()
}

// ---- entry points for member devices ----
//
// Each returns handled=false when m is not managed (controller nil, not
// enabled, or m not a member); the device then does what it does today.
// errAutoOffClosed means the command was refused without a driver call.

// setPower is SetValue(on) of a member device.
func (c *autoOffController) setPower(m autoOffMember, on bool) (handled bool, err error) {
	e := c.managed(m)
	if e == nil {
		return false, nil
	}
	return true, c.withSlot(e, func() error { return c.commandLocked(e, m, on) })
}

// toggle is Toggle of a member device: its direction comes from the entry's
// effective state under the slot. An unknown state does nothing (the read
// error is returned).
func (c *autoOffController) toggle(m autoOffMember) (handled bool, err error) {
	e := c.managed(m)
	if e == nil {
		return false, nil
	}
	return true, c.withSlot(e, func() error {
		on, err := c.effectiveStateLocked(e, m)
		if err != nil {
			return fmt.Errorf("toggle: state unknown: %w", err)
		}
		if e.analog && !on {
			// Resolving to on is a power write on: no no-op check.
			lm := m.(autoOffLevelMember)
			return c.levelWriteLocked(e, lm, autoOffCommand, 0, lm.restoreLevel(), false)
		}
		return c.commandLocked(e, m, !on)
	})
}

// setLevelPct is SetBrightness(pct) of an analog-only member: the level is
// the power, so it is a power write (the minimum is off, anything above is
// on and sets a full period whatever the entry's state was).
func (c *autoOffController) setLevelPct(m autoOffLevelMember, pct int) (handled bool, err error) {
	e := c.managed(m)
	if e == nil || !e.analog {
		return false, nil
	}
	native := convertIntRange(clampPct(pct), 0, 100, e.min, e.max)
	return true, c.withSlot(e, func() error {
		return c.levelWriteLocked(e, m, autoOffCommand, 0, native, true)
	})
}

// adjustLevelPct is a relative brightness change (adjust_brightness,
// brightness_up/down) of an analog-only member: read, compute and write all
// happen under the slot, starting from the effective level (the minimum
// inside the trust window of an accepted off).
func (c *autoOffController) adjustLevelPct(m autoOffLevelMember, delta int) (handled bool, err error) {
	e := c.managed(m)
	if e == nil || !e.analog {
		return false, nil
	}
	return true, c.withSlot(e, func() error {
		cur, err := c.effectiveLevelLocked(e, m)
		if err != nil {
			return fmt.Errorf("%w: %w", errBrightnessRead, err)
		}
		pct := clampPct(convertIntRange(cur, e.min, e.max, 0, 100) + delta)
		native := convertIntRange(pct, 0, 100, e.min, e.max)
		return c.levelWriteLocked(e, m, autoOffCommand, 0, native, true)
	})
}

// touch is called after a brightness or colour write to a separate output
// (not the power output) has succeeded. It takes the slot briefly and, if a
// deadline is running, restarts the full period (Q4); otherwise nothing.
// The level write itself must be made outside the slot.
func (c *autoOffController) touch(m autoOffMember) (handled bool, err error) {
	e := c.managed(m)
	if e == nil {
		return false, nil
	}
	return true, c.withSlot(e, func() error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.closed && !e.deadline.IsZero() {
			c.setDeadlineLocked(e, c.now().Add(e.period))
		}
		return nil
	})
}

// autoOffCommandResult turns the result of a member device's command into
// what the device's command variant returns: errAutoOffClosed (the command
// was refused, nothing was read or written) is returned so callers such as
// the provider can report a failed result; any other error (a driver
// rejection, an unknown state for a toggle) is logged and dropped, as the
// devices' commands have always dropped them.
func autoOffCommandResult(logger *log.Logger, name string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errAutoOffClosed):
		logger.Debug("command refused, instance closing", "device", name)
		return err
	default:
		logger.Error("command failed", "device", name, "err", err)
		return nil
	}
}

// readState is the provider's readback of a member device after a command
// (toggle, brightness): refused without a driver call when the controller is
// closed, counted in flight otherwise. It does not take the slot.
func (c *autoOffController) readState(m autoOffMember, read func() (bool, error)) (handled bool, state bool, err error) {
	if c.managed(m) == nil {
		return false, false, nil
	}
	c.mu.Lock()
	err = c.admitLocked()
	c.mu.Unlock()
	if err != nil {
		return true, false, err
	}
	defer c.done()
	state, err = read()
	return true, state, err
}

// ---- expiry ----

// expire is the timer callback of deadline generation gen.
func (c *autoOffController) expire(e *autoOffEntry, gen uint64) {
	err := c.withSlot(e, func() error {
		m := e.members[0]
		if e.analog {
			// As a manual off does, remember the current level first, so the
			// next on restores a level set from outside (wall dimmer, another
			// member). It is the entry's, so every member remembers it.
			// Best effort: a read error is ignored. The read is skipped for a
			// superseded expiry, and admission (closed, timerGen) is checked
			// again in powerWriteLocked, after the read and immediately before
			// the setter.
			c.mu.Lock()
			current := !c.closed && !e.deadline.IsZero() && e.timerGen == gen
			c.mu.Unlock()
			if current {
				if cur, err := c.effectiveLevelLocked(e, m.(autoOffLevelMember)); err == nil {
					for _, mm := range e.members {
						if lm, ok := mm.(autoOffLevelMember); ok {
							lm.rememberLevel(cur)
						}
					}
				}
			}
			return c.levelWriteLocked(e, m.(autoOffLevelMember), autoOffExpiry, gen, e.min, false)
		}
		return c.powerWriteLocked(e, autoOffExpiry, gen, false, nil, func() error { return m.powerWrite(false) })
	})
	if err == nil {
		c.logger.Info("auto-off switched off", "output", e.output, "period", e.period)
	}
}

// ---- timed control support ----

// registerRevert registers a timed-control revert for e (keyed by the
// entry), replacing any earlier one, in one controller-mutex operation that
// checks both closed flags; it creates the timer only when both are open.
// The caller holds e.slot.
func (c *autoOffController) registerRevert(tc *timedController, e *autoOffEntry, dev Controllable, revertTo bool, d time.Duration) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return false
	}
	tc.mu.Lock()
	tcClosed := tc.closed
	tc.mu.Unlock()
	if tcClosed {
		return false
	}
	c.dropRevertLocked(e)
	c.token++
	token := c.token
	cancel := tc.afterFunc(d, func() { tc.fireManagedRevert(e, token) })
	e.revert = &pendingRevert{cancel: cancel, revertTo: revertTo, token: token, dev: dev}
	return true
}

// pendingRevertOf returns e's registered revert (nil if none).
func (c *autoOffController) pendingRevertOf(e *autoOffEntry) *pendingRevert {
	c.mu.Lock()
	defer c.mu.Unlock()
	return e.revert
}

// takeRevert removes and returns e's revert if it still carries token.
func (c *autoOffController) takeRevert(e *autoOffEntry, token uint64) *pendingRevert {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := e.revert
	if r == nil || r.token != token {
		return nil
	}
	e.revert = nil
	return r
}

// cancelReverts cancels every registered revert (timedController.Close).
func (c *autoOffController) cancelReverts() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, e := range c.entries {
		c.dropRevertLocked(e)
	}
}

// ---- observation ----

// Start starts observation when the controller is enabled: one reader
// goroutine per driver, reading its entries one after another every
// autoOffObserveEvery, bound to ctx. Setup calls it at its end.
func (c *autoOffController) Start(ctx context.Context) {
	if !c.Enabled() {
		return
	}
	c.mu.Lock()
	if c.closed || c.started {
		c.mu.Unlock()
		return
	}
	c.started = true
	ctx, cancel := context.WithCancel(ctx)
	c.stopRead = cancel
	groups := map[string][]*autoOffEntry{}
	for _, e := range c.entries {
		groups[e.driver] = append(groups[e.driver], e)
	}
	c.mu.Unlock()

	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		go c.runReader(ctx, groups[k])
	}
}

func (c *autoOffController) runReader(ctx context.Context, entries []*autoOffEntry) {
	for {
		for _, e := range entries {
			if ctx.Err() != nil {
				return
			}
			c.observe(ctx, e)
		}
		wake := make(chan struct{})
		cancel := c.afterFunc(autoOffObserveEvery, func() { close(wake) })
		select {
		case <-ctx.Done():
			cancel()
			return
		case <-wake:
		}
	}
}

// observe reads e's power output once and applies the reading, in one
// controller-mutex operation, only if the controller is open, the reader not
// cancelled, no write is in progress, writeSeq is unchanged since the read
// started, and the read started after the trust window.
func (c *autoOffController) observe(ctx context.Context, e *autoOffEntry) {
	c.mu.Lock()
	if c.closed || e.writing {
		c.mu.Unlock()
		return
	}
	seq := e.writeSeq
	start := c.now()
	c.inflight++
	c.mu.Unlock()

	on, err := e.members[0].rawPowerState()
	if hook := c.testHookAfterRead; hook != nil {
		hook(e)
	}

	c.mu.Lock()
	c.doneLocked()
	if err != nil || c.closed || ctx.Err() != nil || e.writing || e.writeSeq != seq ||
		(e.trustSet && !start.After(e.trustUntil)) {
		c.mu.Unlock()
		return
	}
	var started, cleared bool
	switch {
	case on && e.deadline.IsZero():
		c.setDeadlineLocked(e, c.now().Add(e.period))
		started = true
	case !on && !e.deadline.IsZero():
		c.clearDeadlineLocked(e)
		cleared = true
	}
	c.mu.Unlock()

	// Logged after unlocking: the controller mutex is a leaf.
	switch {
	case started:
		c.logger.Debug("auto-off: output read on, timer started", "output", e.output, "period", e.period)
	case cleared:
		c.logger.Debug("auto-off: output read off, timer cleared", "output", e.output)
	}
}

// ---- shutdown ----

// Close marks the controller closed (nothing is admitted afterwards), cancels
// timers, reverts and readers, then waits up to autoOffCloseWait for the
// driver calls counted in flight. Calls still inside a driver after that are
// abandoned (Q13): when they return they set no deadline and register no
// revert. Safe to call more than once.
func (c *autoOffController) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		// A later call waits for the first call's drain (same channel, same
		// bound), so a caller that closes drivers next never skips it.
		done := c.closeDone
		c.mu.Unlock()
		<-done
		return
	}
	c.closed = true
	c.closeDone = make(chan struct{})
	defer close(c.closeDone)
	for _, e := range c.entries {
		c.clearDeadlineLocked(e)
		c.dropRevertLocked(e)
	}
	if c.stopRead != nil {
		c.stopRead()
	}
	var drained chan struct{}
	if c.inflight > 0 {
		drained = make(chan struct{})
		c.drained = drained
	}
	c.mu.Unlock()

	if drained == nil {
		return
	}
	timeout := make(chan struct{})
	stop := c.afterFunc(autoOffCloseWait, func() { close(timeout) })
	select {
	case <-drained:
		stop()
	case <-timeout:
		c.logger.Warn("auto-off: driver calls still in progress after close wait, continuing", "wait", autoOffCloseWait)
	}
}

func clampPct(pct int) int {
	return max(0, min(100, pct))
}
