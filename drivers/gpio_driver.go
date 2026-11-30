package drivers

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/logging"
	"github.com/hubertat/swkit/mqtt"

	"github.com/stianeikeland/go-rpio/v4"
)

const gpioDriverName = "gpio"
const filterLoopInterval = 1 * time.Millisecond

type GpIO struct {
	InvertInputs  bool
	InvertOutputs bool

	FilterInputsMs uint

	inputs         []GpInput
	outputs        []GpOutput
	isReady        bool
	filterTimer    *time.Ticker
	quitFilterLoop chan bool
	// filterStop stops the filter loop started by the last Setup exactly
	// once, so a second Close does not send on the closed quit channel. It
	// is not under lifeMu: the loop reads pins through the fence.
	filterStop *sync.Once
	logger     *log.Logger

	// Lifetime fence. go-rpio reads and writes pins by dereferencing a
	// memory mapping that Close unmaps, with no locking of its own, and a
	// pin access can still arrive around a reload (state provider, timed
	// control, auto-off). Every pin access therefore holds lifeMu for
	// reading and checks closed; Close takes it for writing, sets closed and
	// only then unmaps. After that every access returns errGpioClosed
	// instead of touching memory.
	lifeMu sync.RWMutex
	closed bool

	// mem is the pin-level memory access; nil means go-rpio (rpioMemory).
	// Tests substitute a stub.
	mem gpioMemory
	// beforePinAccess, when set (tests only), runs at the start of every
	// pin read and write, before the fence is entered.
	beforePinAccess func(write bool, pin uint8)
}

// errGpioClosed is returned by pin reads and writes after the driver closed.
var errGpioClosed = errors.New("gpio driver: closed")

// gpioMemory is the pin-level access the driver uses: go-rpio in
// production (rpioMemory), a stub in tests.
type gpioMemory interface {
	Open() error
	Close() error
	Read(pin uint8) rpio.State
	Write(pin uint8, state rpio.State)
	Input(pin uint8)
	PullUp(pin uint8)
	Output(pin uint8)
}

// rpioMemory is gpioMemory backed by go-rpio's memory mapping.
type rpioMemory struct{}

func (rpioMemory) Open() error                       { return rpio.Open() }
func (rpioMemory) Close() error                      { return rpio.Close() }
func (rpioMemory) Read(pin uint8) rpio.State         { return rpio.Pin(pin).Read() }
func (rpioMemory) Write(pin uint8, state rpio.State) { rpio.Pin(pin).Write(state) }
func (rpioMemory) Input(pin uint8)                   { rpio.Pin(pin).Input() }
func (rpioMemory) PullUp(pin uint8)                  { rpio.Pin(pin).PullUp() }
func (rpioMemory) Output(pin uint8)                  { rpio.Pin(pin).Output() }

func (gp *GpIO) memory() gpioMemory {
	if gp.mem == nil {
		return rpioMemory{}
	}
	return gp.mem
}

// readPin reads a pin through the lifetime fence.
func (gp *GpIO) readPin(pin uint8) (rpio.State, error) {
	if gp.beforePinAccess != nil {
		gp.beforePinAccess(false, pin)
	}
	gp.lifeMu.RLock()
	defer gp.lifeMu.RUnlock()
	if gp.closed {
		return rpio.Low, errGpioClosed
	}
	return gp.memory().Read(pin), nil
}

// writePin writes a pin through the lifetime fence.
func (gp *GpIO) writePin(pin uint8, state rpio.State) error {
	if gp.beforePinAccess != nil {
		gp.beforePinAccess(true, pin)
	}
	gp.lifeMu.RLock()
	defer gp.lifeMu.RUnlock()
	if gp.closed {
		return errGpioClosed
	}
	gp.memory().Write(pin, state)
	return nil
}

type GpInput struct {
	driver *GpIO
	pin    uint8
	invert bool
	// debouncing/filter: lastChanged and lastState belong to the filter
	// loop; filteredState is published to readers through an atomic.
	filterDuration time.Duration
	filteredState  atomic.Bool
	lastChanged    time.Time
	lastState      bool
}

type GpOutput struct {
	driver *GpIO
	pin    uint8
	invert bool
}

func (gpi *GpInput) ioStateToBool(state rpio.State) bool {
	if gpi.invert {
		return state == 0
	} else {
		return state == 1
	}
}

func (gpi *GpInput) filterState() {
	raw, err := gpi.driver.readPin(gpi.pin)
	if err != nil {
		return
	}
	currentState := gpi.ioStateToBool(raw)

	if gpi.lastChanged.IsZero() {
		if currentState == gpi.filteredState.Load() {
			return
		}
		gpi.lastChanged = time.Now()
		gpi.lastState = currentState
	} else {
		if time.Since(gpi.lastChanged) >= gpi.filterDuration {
			if currentState == gpi.lastState {
				gpi.filteredState.Store(currentState)
			}
			gpi.lastChanged = time.Time{}
		}
	}
}

func (gpi *GpInput) GetState() (state bool, err error) {
	if gpi.filterDuration == 0 {
		raw, err := gpi.driver.readPin(gpi.pin)
		if err != nil {
			return false, err
		}
		return gpi.ioStateToBool(raw), nil
	}

	// A filtered input serves its last filtered state without touching
	// memory, but after Close it fails like every other access.
	gpi.driver.lifeMu.RLock()
	defer gpi.driver.lifeMu.RUnlock()
	if gpi.driver.closed {
		return false, errGpioClosed
	}
	return gpi.filteredState.Load(), nil
}

func (gpi *GpInput) String() string {
	return GetIoIdString(gpioDriverName, IoTypeDigitalInput, strconv.Itoa(int(gpi.pin)))
}

func (gpi *GpInput) IsHealthy() bool {
	return true
}

// level returns the pin level that represents state, honouring invert.
func (gpo *GpOutput) level(state bool) rpio.State {
	if gpo.invert {
		state = !state
	}
	if state {
		return rpio.High
	}
	return rpio.Low
}

func (gpo *GpOutput) Set(state bool) error {
	return gpo.driver.writePin(gpo.pin, gpo.level(state))
}

func (gpo *GpOutput) GetState() (state bool, err error) {
	raw, err := gpo.driver.readPin(gpo.pin)
	if err != nil {
		return false, err
	}
	return raw == gpo.level(true), nil
}

func (gpo *GpOutput) String() string {
	return GetIoIdString(gpioDriverName, IoTypeDigitalOutput, strconv.Itoa(int(gpo.pin)))
}

func (gpo *GpOutput) SetOnStateUpdate(onStateUpdate func(bool)) error {
	return errors.New("SetOnStateUpdate not supported")
}

func (gpo *GpOutput) IsHealthy() bool {
	return true
}

func (gp *GpIO) filterLoop() {
	for {
		select {
		case <-gp.quitFilterLoop:
			return
		case <-gp.filterTimer.C:
			for ix := range gp.inputs {
				gp.inputs[ix].filterState()
			}
		}
	}
}

func (gp *GpIO) Setup(ctx context.Context, ios []string) error {
	gp.logger = logging.NewLogger(logging.PrefixGpio)

	gp.lifeMu.Lock()
	gp.closed = false
	gp.lifeMu.Unlock()

	mem := gp.memory()
	err := mem.Open()
	if err != nil {
		return errors.Join(err, fmt.Errorf("failed to Setup gpio driver: failed to open rpio"))
	}

	gp.logger.Debug("setup starting", "inputCount", len(ios))
	for _, io := range ios {
		driver, ioType, ioId, err := ResolveIoIdString(io)
		if err != nil {
			return errors.Join(errors.New("invalid io id format, expected 3 parts separated by '|'"), err)
		}

		if !strings.EqualFold(driver, gp.String()) {
			return errors.New("invalid io, driver name mismatch")
		}

		switch ioType {
		case IoTypeDigitalInput:
			pin, err := strconv.Atoi(ioId)
			if err != nil {
				return errors.Join(err, errors.New("failed to convert input pin to int"))
			}
			if pin > 255 || pin < 0 {
				return errors.Join(err, errors.New("input pin out of range (gpio takes uint8 pin id)"))
			}
			mem.Input(uint8(pin))
			mem.PullUp(uint8(pin))
			gp.inputs = append(gp.inputs, GpInput{
				driver:         gp,
				pin:            uint8(pin),
				invert:         gp.InvertInputs,
				filterDuration: time.Millisecond * time.Duration(gp.FilterInputsMs),
			})

		case IoTypeDigitalOutput:
			pin, err := strconv.Atoi(ioId)
			if err != nil {
				return errors.Join(err, errors.New("failed to convert output pin to int"))
			}
			if pin > 255 || pin < 0 {
				return errors.Join(err, errors.New("output pin out of range (gpio takes uint8 pin id)"))
			}

			mem.Output(uint8(pin))
			gp.outputs = append(gp.outputs, GpOutput{driver: gp, pin: uint8(pin), invert: gp.InvertOutputs})
		default:
			return errors.New("unsupported io type: " + ioType.String())
		}
	}

	// Seed every filtered input with its current state before the filter
	// loop starts, so the loop never runs against an unseeded state.
	for ix := range gp.inputs {
		in := &gp.inputs[ix]
		if in.filterDuration > 0 {
			if raw, err := gp.readPin(in.pin); err == nil {
				in.filteredState.Store(in.ioStateToBool(raw))
			}
		}
	}

	gp.quitFilterLoop = make(chan bool)
	if gp.FilterInputsMs > 0 {
		if time.Duration(gp.FilterInputsMs)*time.Millisecond <= filterLoopInterval {
			return errors.New("failed to start filter loop: filter duration must be longer than loop interval (1ms)")
		}
		gp.filterTimer = time.NewTicker(filterLoopInterval)
		gp.filterStop = &sync.Once{}
		go gp.filterLoop()
	}

	gp.isReady = true
	return nil
}

func (gp *GpIO) SetMqtt(publisher mqtt.Publisher) (topics []mqtt.MqttHandler) {
	return
}

func (gp *GpIO) String() string {
	return gpioDriverName
}

func (gp *GpIO) IsReady() bool {
	return gp.isReady
}

// Close switches every output off and unmaps GPIO memory. Pin accesses
// already inside the fence finish first; any later one returns
// errGpioClosed without touching memory.
func (gp *GpIO) Close() error {
	// Stop the filter loop before taking the fence: it reads pins through
	// the fence, and must not be left waiting on lifeMu while Close holds it.
	// Only once per Setup, so Close is idempotent.
	if gp.filterTimer != nil && gp.filterStop != nil {
		timer, quit := gp.filterTimer, gp.quitFilterLoop
		gp.filterStop.Do(func() {
			timer.Stop()
			quit <- true
			close(quit)
		})
	}

	gp.lifeMu.Lock()
	defer gp.lifeMu.Unlock()
	if gp.closed {
		return nil
	}
	gp.isReady = false
	mem := gp.memory()
	for _, output := range gp.outputs {
		mem.Write(output.pin, output.level(false))
	}
	gp.closed = true
	return mem.Close()
}

func (gp *GpIO) GetDigitalInput(id string) (input DigitalInput, err error) {
	pin, err := strconv.Atoi(id)
	if err != nil {
		err = errors.Join(err, errors.New("failed to convert output pin to int"))
		return
	}
	if pin < 0 || pin > 255 {
		err = fmt.Errorf("pin id out (%d) of range gpio takes uint8 pin", pin)
		return
	}
	for ix := range gp.inputs {
		if gp.inputs[ix].pin == uint8(pin) {
			input = &gp.inputs[ix]
			return
		}
	}

	err = fmt.Errorf("GpIO Input (id: %s) not found", id)
	return
}

func (gp *GpIO) GetDigitalOutput(id string) (output DigitalOutput, err error) {
	pin, err := strconv.Atoi(id)
	if err != nil {
		err = errors.Join(err, errors.New("failed to convert output pin to int"))
		return
	}
	if pin > 255 || pin < 0 {
		err = fmt.Errorf("pin id out (%d) of range gpio takes uint8 pin", pin)
		return
	}
	for ix, out := range gp.outputs {
		if out.pin == uint8(pin) {
			output = &gp.outputs[ix]
			return
		}
	}

	err = fmt.Errorf("GpIO Output (id: %s) not found", id)
	return
}

func (gp *GpIO) GetAllIo() (inputs []string, outputs []string) {
	for ix := range gp.inputs {
		inputs = append(inputs, fmt.Sprintf("%d", gp.inputs[ix].pin))
	}

	for _, output := range gp.outputs {
		outputs = append(outputs, fmt.Sprintf("%d", output.pin))
	}

	return
}

func (gp *GpIO) GetAnalogOutput(id string) (AnalogOutput, error) {
	return nil, errors.New("analog ouput not implemented in GPIO driver")
}

func (gp *GpIO) GetRgbwOutput(id string) (RgbwOutput, error) {
	return nil, errors.New("rgbw ouput not implemented in GPIO driver")
}

// GetPushEventEmitter returns a PushEventEmitter for the given pin.
func (gp *GpIO) GetPushEventEmitter(id string) (PushEventEmitter, error) {
	return nil, errors.New("push event emitter not implemented in GPIO driver")
}

// Status returns a summary of the driver's current state
func (gp *GpIO) Status() string {
	filterInfo := ""
	if gp.FilterInputsMs > 0 {
		filterInfo = fmt.Sprintf(" filter:%dms", gp.FilterInputsMs)
	}
	return fmt.Sprintf("in:%d out:%d%s", len(gp.inputs), len(gp.outputs), filterInfo)
}
