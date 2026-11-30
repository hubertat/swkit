package swkit

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	drivers "github.com/hubertat/swkit/drivers"
)

// Scriptable, concurrency-safe fake outputs for controller and wiring tests.
//
// Each fake keeps the hardware value as a history of changes in time, read
// through an injectable clock (now), and can be scripted to behave like the
// real drivers do:
//
//   - lag: a reading reports the hardware value as it was lag ago (MQTT push
//     delay, Grenton cache), see SetLag; Flush makes readings current.
//   - polling (Wago style): readings come from the most recent poll, polls
//     happen every interval from a start time, and a reading is only valid
//     for validity after its poll (one second on Wago), after which reads
//     fail as stale; see SetPolling.
//   - cached-equality skipping (Grenton style): Set does nothing, and reports
//     success, when the requested value equals the current reading, and fails
//     when that reading fails (Grenton's Set fails when its own GetState
//     does); see SetSkipEqualToReading.
//   - errors: SetWriteError / SetReadError make every Set / GetState fail
//     until cleared with nil.
//   - blocking: BlockNextWrite / BlockNextRead hold the next call inside the
//     "driver" until the returned gate is released. A blocked write takes
//     effect (or fails, per the write error at release time) when released;
//     a blocked read samples the value when it is called and returns that
//     sample when released, like a driver answer that arrives late. The read
//     gate is taken by whichever GetState comes next, from any caller (an
//     observer, the provider, a device decision); IsHealthy never takes it.
//
// Lag and polling are alternative reading models and cannot be combined:
// SetPolling panics while a lag is set, and SetLag while polling is on.
//
// Outside changes (a wall switch, another controller) are made with
// SetHardware. Every accepted Set is recorded (Writes); Calls counts every
// Set call, including failed and skipped ones.

// fakeWrite is one accepted write, at the time it took effect.
type fakeWrite[T comparable] struct {
	At    time.Time
	Value T
}

// fakeGate holds one blocked driver call.
type fakeGate struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func newFakeGate() *fakeGate {
	return &fakeGate{entered: make(chan struct{}), release: make(chan struct{})}
}

// Entered is closed once the blocked call has arrived in the fake.
func (g *fakeGate) Entered() <-chan struct{} { return g.entered }

// Release lets the blocked call continue. Safe to call more than once.
func (g *fakeGate) Release() { g.once.Do(func() { close(g.release) }) }

// fakeChannel is the shared core of the fake outputs.
type fakeChannel[T comparable] struct {
	mu   sync.Mutex
	now  func() time.Time
	name string

	history []fakeWrite[T] // hardware value changes, oldest first; never empty

	lag time.Duration

	polling      bool
	pollStart    time.Time
	pollInterval time.Duration
	pollValidity time.Duration

	skipEqual  bool
	dropWrites bool
	writeErr   error
	readErr    error

	nextWriteGate *fakeGate
	nextReadGate  *fakeGate

	calls  int
	reads  int
	writes []fakeWrite[T]
}

func newFakeChannel[T comparable](name string, initial T) *fakeChannel[T] {
	return &fakeChannel[T]{
		name:    name,
		now:     time.Now,
		history: []fakeWrite[T]{{At: time.Time{}, Value: initial}},
	}
}

// valueAtLocked returns the hardware value as it was at t.
func (c *fakeChannel[T]) valueAtLocked(t time.Time) T {
	v := c.history[0].Value
	for _, h := range c.history {
		if h.At.After(t) {
			break
		}
		v = h.Value
	}
	return v
}

func (c *fakeChannel[T]) hardwareLocked() T {
	return c.history[len(c.history)-1].Value
}

func (c *fakeChannel[T]) setHardwareLocked(v T) {
	c.history = append(c.history, fakeWrite[T]{At: c.now(), Value: v})
}

// readingLocked returns what a read would report now.
func (c *fakeChannel[T]) readingLocked() (T, error) {
	var zero T
	if c.readErr != nil {
		return zero, c.readErr
	}
	now := c.now()
	if c.polling {
		if now.Before(c.pollStart) {
			return zero, fmt.Errorf("fake %s: not polled yet", c.name)
		}
		k := now.Sub(c.pollStart) / c.pollInterval
		lastPoll := c.pollStart.Add(k * c.pollInterval)
		if now.Sub(lastPoll) > c.pollValidity {
			return zero, fmt.Errorf("fake %s: state is stale, last poll %s ago", c.name, now.Sub(lastPoll))
		}
		return c.valueAtLocked(lastPoll), nil
	}
	return c.valueAtLocked(now.Add(-c.lag)), nil
}

func (c *fakeChannel[T]) read() (T, error) {
	c.mu.Lock()
	c.reads++
	gate := c.nextReadGate
	c.nextReadGate = nil
	v, err := c.readingLocked()
	c.mu.Unlock()
	if gate != nil {
		close(gate.entered)
		<-gate.release
	}
	return v, err
}

func (c *fakeChannel[T]) write(v T) error {
	c.mu.Lock()
	c.calls++
	gate := c.nextWriteGate
	c.nextWriteGate = nil
	c.mu.Unlock()
	if gate != nil {
		close(gate.entered)
		<-gate.release
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.writeErr != nil {
		return c.writeErr
	}
	if c.skipEqual {
		cur, err := c.readingLocked()
		if err != nil {
			return fmt.Errorf("fake %s: set: read cached state: %w", c.name, err)
		}
		if cur == v {
			return nil
		}
	}
	if c.dropWrites {
		return nil // accepted, never carried out (a lost MQTT message)
	}
	c.setHardwareLocked(v)
	c.writes = append(c.writes, fakeWrite[T]{At: c.now(), Value: v})
	return nil
}

// ---- scripting API, shared by the three fakes ----

// SetClock makes the fake read time from now (e.g. a fake clock's Now).
func (c *fakeChannel[T]) SetClock(now func() time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// SetLag makes readings report the hardware value as it was lag ago. It
// panics while polling is on (the two reading models do not combine).
func (c *fakeChannel[T]) SetLag(lag time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.polling && lag != 0 {
		panic(fmt.Sprintf("fake %s: SetLag while polling is on", c.name))
	}
	c.lag = lag
}

// Flush makes readings current: every past change is visible immediately.
func (c *fakeChannel[T]) Flush() {
	c.mu.Lock()
	defer c.mu.Unlock()
	v := c.hardwareLocked()
	c.history = []fakeWrite[T]{{At: time.Time{}, Value: v}}
}

// SetPolling switches to Wago-style readings: polls at start, start +
// interval, ...; a reading reports the hardware value at the last poll and
// fails as stale once more than validity has passed since it. Zero interval
// switches polling off. It panics while a lag is set (the two reading models
// do not combine).
func (c *fakeChannel[T]) SetPolling(start time.Time, interval, validity time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if interval > 0 && c.lag != 0 {
		panic(fmt.Sprintf("fake %s: SetPolling while a lag is set", c.name))
	}
	c.polling = interval > 0
	c.pollStart, c.pollInterval, c.pollValidity = start, interval, validity
}

// SetSkipEqualToReading makes Set a successful no-op when the value equals
// the current reading (Grenton compares against its cached state).
func (c *fakeChannel[T]) SetSkipEqualToReading(skip bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.skipEqual = skip
}

// SetDropWrites makes Set report success without changing the hardware or
// recording a write, like a command the driver accepted but the device never
// received.
func (c *fakeChannel[T]) SetDropWrites(drop bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.dropWrites = drop
}

// SetWriteError makes every Set fail with err (nil clears it).
func (c *fakeChannel[T]) SetWriteError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writeErr = err
}

// SetReadError makes every read fail with err (nil clears it).
func (c *fakeChannel[T]) SetReadError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.readErr = err
}

// BlockNextWrite holds the next Set inside the fake until the gate is
// released.
func (c *fakeChannel[T]) BlockNextWrite() *fakeGate {
	g := newFakeGate()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextWriteGate = g
	return g
}

// BlockNextRead holds the next read (GetState, whoever calls it next) inside
// the fake until the gate is released; it returns the value sampled when it
// was called. IsHealthy does not take the gate.
func (c *fakeChannel[T]) BlockNextRead() *fakeGate {
	g := newFakeGate()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextReadGate = g
	return g
}

// SetHardware changes the hardware value from outside swkit (wall switch,
// another controller) at the current time. It is not recorded as a write.
func (c *fakeChannel[T]) SetHardware(v T) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.setHardwareLocked(v)
}

// Hardware returns the real (not the reported) value.
func (c *fakeChannel[T]) Hardware() T {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hardwareLocked()
}

// Writes returns the accepted writes so far, in order.
func (c *fakeChannel[T]) Writes() []fakeWrite[T] {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]fakeWrite[T](nil), c.writes...)
}

// Calls counts every Set call, including failed and skipped ones.
func (c *fakeChannel[T]) Calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

// Reads counts every read (GetState) call, including failed ones.
func (c *fakeChannel[T]) Reads() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

func (c *fakeChannel[T]) String() string { return c.name }

// IsHealthy reports whether a read would succeed now. It neither counts as a
// read nor takes a BlockNextRead gate.
func (c *fakeChannel[T]) IsHealthy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.readingLocked()
	return err == nil
}

// ---- the three output types ----

// fakeDigitalOutput is a scriptable drivers.DigitalOutput. By default it does
// not support state callbacks; EnableStateCallback makes it accept one and
// call it after every accepted Set, from the caller's goroutine, as the Wago
// setter does.
type fakeDigitalOutput struct {
	*fakeChannel[bool]

	cbMu      sync.Mutex
	cbEnabled bool
	cb        func(bool)
}

var _ drivers.DigitalOutput = (*fakeDigitalOutput)(nil)

// newFakeDigitalOutput returns a fake digital output; name is its String(),
// the identity auto-off groups outputs by.
func newFakeDigitalOutput(name string, initial bool) *fakeDigitalOutput {
	return &fakeDigitalOutput{fakeChannel: newFakeChannel(name, initial)}
}

// EnableStateCallback makes SetOnStateUpdate succeed.
func (f *fakeDigitalOutput) EnableStateCallback() {
	f.cbMu.Lock()
	defer f.cbMu.Unlock()
	f.cbEnabled = true
}

func (f *fakeDigitalOutput) GetState() (bool, error) { return f.read() }
func (f *fakeDigitalOutput) Set(v bool) error {
	if err := f.write(v); err != nil {
		return err
	}
	f.cbMu.Lock()
	cb := f.cb
	f.cbMu.Unlock()
	if cb != nil {
		cb(v)
	}
	return nil
}
func (f *fakeDigitalOutput) SetOnStateUpdate(cb func(bool)) error {
	f.cbMu.Lock()
	defer f.cbMu.Unlock()
	if !f.cbEnabled {
		return errors.New("SetOnStateUpdate not supported")
	}
	f.cb = cb
	return nil
}

// fakeAnalogOutput is a scriptable drivers.AnalogOutput.
type fakeAnalogOutput struct {
	*fakeChannel[int]
	min, max int
}

var _ drivers.AnalogOutput = (*fakeAnalogOutput)(nil)

func newFakeAnalogOutput(name string, min, max, initial int) *fakeAnalogOutput {
	return &fakeAnalogOutput{fakeChannel: newFakeChannel(name, initial), min: min, max: max}
}

func (f *fakeAnalogOutput) GetMinMax() (int, int)  { return f.min, f.max }
func (f *fakeAnalogOutput) GetState() (int, error) { return f.read() }
func (f *fakeAnalogOutput) Set(v int) error        { return f.write(v) }

// rgbw is the value of a fakeRgbwOutput.
type rgbw struct{ R, G, B, W uint8 }

// fakeRgbwOutput is a scriptable drivers.RgbwOutput.
type fakeRgbwOutput struct {
	*fakeChannel[rgbw]
}

var _ drivers.RgbwOutput = (*fakeRgbwOutput)(nil)

func newFakeRgbwOutput(name string) *fakeRgbwOutput {
	return &fakeRgbwOutput{newFakeChannel(name, rgbw{})}
}

func (f *fakeRgbwOutput) GetState() (uint8, uint8, uint8, uint8, error) {
	v, err := f.read()
	return v.R, v.G, v.B, v.W, err
}

func (f *fakeRgbwOutput) Set(r, g, b, w uint8) error { return f.write(rgbw{r, g, b, w}) }

// ---- push events and a driver to inject them through Setup ----

// subscribeEmitter is a push-event emitter that records subscriptions and
// can deliver an event as soon as it is subscribed (an input that is
// already firing when the button starts).
type subscribeEmitter struct {
	mu          sync.Mutex
	name        string
	onSubscribe drivers.PushEvent // 0 = deliver nothing on subscribe
	handler     func(drivers.PushEvent)
	subscribed  int
}

var _ drivers.PushEventEmitter = (*subscribeEmitter)(nil)

func (e *subscribeEmitter) Subscribe(_ drivers.PushEvent, handler func(drivers.PushEvent)) error {
	e.mu.Lock()
	e.handler = handler
	e.subscribed++
	ev := e.onSubscribe
	e.mu.Unlock()
	if ev != 0 {
		handler(ev)
	}
	return nil
}

func (e *subscribeEmitter) Emit(ev drivers.PushEvent) {
	e.mu.Lock()
	h := e.handler
	e.mu.Unlock()
	if h != nil {
		h(ev)
	}
}

func (e *subscribeEmitter) Subscriptions() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.subscribed
}

func (e *subscribeEmitter) String() string  { return e.name }
func (e *subscribeEmitter) IsHealthy() bool { return true }

// fakeIoDriver is an IoDriver serving the fakes above by io name, for tests
// that go through SwKit.Setup (inject it with SwKit.extraDrivers). Outputs
// can be pre-registered (to share them between an old and a new instance);
// otherwise they are created on first use with a name derived from the io
// id. Its Close calls closeFn, when set.
type fakeIoDriver struct {
	mu       sync.Mutex
	name     string
	digital  map[string]*fakeDigitalOutput
	analog   map[string]*fakeAnalogOutput
	rgbws    map[string]*fakeRgbwOutput
	emitters map[string]*subscribeEmitter
	setupIos []string
	closeFn  func() error
	closed   bool
	// now, when set, is the clock of every output created afterwards.
	now func() time.Time
	// aliases maps an io name to the canonical one it resolves to (as Wago
	// resolves "01" and "1", or module:index and the global index, to one
	// output); see Alias.
	aliases map[string]string
}

// Alias makes io name alias resolve to the output of canonical (same object,
// same String()), as a real driver resolving two spellings of one output.
func (d *fakeIoDriver) Alias(alias, canonical string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.aliases == nil {
		d.aliases = map[string]string{}
	}
	d.aliases[alias] = canonical
}

// canonicalLocked resolves an alias; callers hold d.mu.
func (d *fakeIoDriver) canonicalLocked(id string) string {
	if c, ok := d.aliases[id]; ok {
		return c
	}
	return id
}

var _ drivers.IoDriver = (*fakeIoDriver)(nil)

func newFakeIoDriver(name string) *fakeIoDriver {
	return &fakeIoDriver{
		name:     name,
		digital:  map[string]*fakeDigitalOutput{},
		analog:   map[string]*fakeAnalogOutput{},
		rgbws:    map[string]*fakeRgbwOutput{},
		emitters: map[string]*subscribeEmitter{},
	}
}

func (d *fakeIoDriver) Setup(_ context.Context, ios []string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.setupIos = append([]string(nil), ios...)
	return nil
}

func (d *fakeIoDriver) Close() error {
	d.mu.Lock()
	d.closed = true
	fn := d.closeFn
	d.mu.Unlock()
	if fn != nil {
		return fn()
	}
	return nil
}

func (d *fakeIoDriver) String() string { return d.name }
func (d *fakeIoDriver) IsReady() bool  { return true }

func (d *fakeIoDriver) GetDigitalInput(id string) (drivers.DigitalInput, error) {
	return nil, errors.New("fake driver: no digital inputs")
}

func (d *fakeIoDriver) GetDigitalOutput(id string) (drivers.DigitalOutput, error) {
	return d.Digital(id), nil
}

func (d *fakeIoDriver) GetAnalogOutput(id string) (drivers.AnalogOutput, error) {
	return d.Analog(id), nil
}

func (d *fakeIoDriver) GetRgbwOutput(id string) (drivers.RgbwOutput, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	o, ok := d.rgbws[id]
	if !ok {
		o = newFakeRgbwOutput(drivers.GetIoIdString(d.name, drivers.IoTypeRgbwOutput, id))
		if d.now != nil {
			o.SetClock(d.now)
		}
		d.rgbws[id] = o
	}
	return o, nil
}

func (d *fakeIoDriver) GetPushEventEmitter(id string) (drivers.PushEventEmitter, error) {
	return d.Emitter(id), nil
}

// Digital returns (creating if needed) the digital output for io name id.
func (d *fakeIoDriver) Digital(id string) *fakeDigitalOutput {
	d.mu.Lock()
	defer d.mu.Unlock()
	id = d.canonicalLocked(id)
	o, ok := d.digital[id]
	if !ok {
		o = newFakeDigitalOutput(drivers.GetIoIdString(d.name, drivers.IoTypeDigitalOutput, id), false)
		if d.now != nil {
			o.SetClock(d.now)
		}
		d.digital[id] = o
	}
	return o
}

// Analog returns (creating if needed, range 0-100) the analog output for id.
func (d *fakeIoDriver) Analog(id string) *fakeAnalogOutput {
	d.mu.Lock()
	defer d.mu.Unlock()
	id = d.canonicalLocked(id)
	o, ok := d.analog[id]
	if !ok {
		o = newFakeAnalogOutput(drivers.GetIoIdString(d.name, drivers.IoTypeAnalogOutput, id), 0, 100, 0)
		if d.now != nil {
			o.SetClock(d.now)
		}
		d.analog[id] = o
	}
	return o
}

// Emitter returns (creating if needed) the push-event emitter for id.
func (d *fakeIoDriver) Emitter(id string) *subscribeEmitter {
	d.mu.Lock()
	defer d.mu.Unlock()
	e, ok := d.emitters[id]
	if !ok {
		e = &subscribeEmitter{name: drivers.GetIoIdString(d.name, drivers.IoTypePushEventEmitter, id)}
		d.emitters[id] = e
	}
	return e
}
