package drivers

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stianeikeland/go-rpio/v4"
)

// stubGpioMemory stands in for go-rpio's memory mapping. It records every
// pin access made after Close unmapped the memory (which on real hardware
// would dereference unmapped memory), and can hold a Read inside the access.
type stubGpioMemory struct {
	mu            sync.Mutex
	pins          map[uint8]rpio.State
	unmapped      bool
	afterUnmap    []string
	holdRead      chan struct{} // when non-nil, Read waits on it
	readEntered   chan struct{}
	closeObserved chan struct{}
}

func newStubGpioMemory() *stubGpioMemory {
	return &stubGpioMemory{pins: map[uint8]rpio.State{}, closeObserved: make(chan struct{})}
}

func (m *stubGpioMemory) Open() error { return nil }

func (m *stubGpioMemory) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unmapped = true
	close(m.closeObserved)
	return nil
}

func (m *stubGpioMemory) access(what string) {
	if m.unmapped {
		m.afterUnmap = append(m.afterUnmap, what)
	}
}

func (m *stubGpioMemory) Read(pin uint8) rpio.State {
	if m.holdRead != nil {
		m.readEntered <- struct{}{}
		<-m.holdRead
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.access("read")
	return m.pins[pin]
}

func (m *stubGpioMemory) Write(pin uint8, state rpio.State) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.access("write")
	m.pins[pin] = state
}

func (m *stubGpioMemory) Input(uint8)  {}
func (m *stubGpioMemory) PullUp(uint8) {}
func (m *stubGpioMemory) Output(uint8) {}

func newStubbedGpio(t *testing.T, mem *stubGpioMemory) (*GpIO, DigitalOutput) {
	t.Helper()
	gp := &GpIO{mem: mem}
	if err := gp.Setup(context.Background(), []string{"gpio|d_out|5", "gpio|d_in|6"}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	out, err := gp.GetDigitalOutput("5")
	if err != nil {
		t.Fatalf("GetDigitalOutput: %v", err)
	}
	return gp, out
}

func TestGpioOutputThroughStubMemory(t *testing.T) {
	mem := newStubGpioMemory()
	_, out := newStubbedGpio(t, mem)
	if err := out.Set(true); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if on, err := out.GetState(); err != nil || !on {
		t.Fatalf("GetState = (%v, %v), want (true, nil)", on, err)
	}

	inverted := &GpIO{mem: newStubGpioMemory(), InvertOutputs: true}
	if err := inverted.Setup(context.Background(), []string{"gpio|d_out|7"}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	invOut, _ := inverted.GetDigitalOutput("7")
	if err := invOut.Set(true); err != nil {
		t.Fatal(err)
	}
	if level := inverted.mem.(*stubGpioMemory).pins[7]; level != rpio.Low {
		t.Errorf("inverted on wrote %v, want Low", level)
	}
	if on, _ := invOut.GetState(); !on {
		t.Error("inverted output reads off after Set(true)")
	}
}

// AC9 (GPIO fence): a pin read and a pin write each held just before the
// access while Close runs neither touch the mapping after unmap; both
// return an error.
func TestGpioFenceAccessHeldAcrossClose(t *testing.T) {
	mem := newStubGpioMemory()
	gp, out := newStubbedGpio(t, mem)
	in, err := gp.GetDigitalInput("6")
	if err != nil {
		t.Fatalf("GetDigitalInput: %v", err)
	}

	arrived := make(chan bool, 2)
	release := make(chan struct{})
	gp.beforePinAccess = func(write bool, pin uint8) {
		arrived <- write
		<-release
	}

	var wg sync.WaitGroup
	var readErr, inputErr, writeErr error
	wg.Add(3)
	go func() { defer wg.Done(); _, readErr = out.GetState() }()
	go func() { defer wg.Done(); writeErr = out.Set(true) }()
	<-arrived
	<-arrived
	// An unfiltered input read after the unmap goes through the same fence.
	go func() {
		defer wg.Done()
		<-mem.closeObserved
		_, inputErr = in.GetState()
	}()

	if err := gp.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	close(release)
	wg.Wait()

	for name, err := range map[string]error{"read": readErr, "write": writeErr, "input read": inputErr} {
		if !errors.Is(err, errGpioClosed) {
			t.Errorf("%s after Close returned %v, want errGpioClosed", name, err)
		}
	}
	if len(mem.afterUnmap) != 0 {
		t.Errorf("memory accessed after unmap: %v", mem.afterUnmap)
	}
	if mem.pins[5] != rpio.Low {
		t.Error("Close did not switch the output off before unmapping")
	}
}

// An access already inside the fence completes before Close unmaps.
func TestGpioCloseWaitsForAccessInProgress(t *testing.T) {
	mem := newStubGpioMemory()
	gp, out := newStubbedGpio(t, mem)
	mem.holdRead = make(chan struct{})
	mem.readEntered = make(chan struct{}, 1)

	readDone := make(chan error, 1)
	go func() {
		_, err := out.GetState()
		readDone <- err
	}()
	<-mem.readEntered

	closeDone := make(chan error, 1)
	go func() { closeDone <- gp.Close() }()
	select {
	case <-closeDone:
		t.Fatal("Close returned while a pin read was inside the fence")
	case <-time.After(50 * time.Millisecond):
	}

	close(mem.holdRead)
	if err := <-readDone; err != nil {
		t.Errorf("read in progress returned %v, want nil", err)
	}
	if err := <-closeDone; err != nil {
		t.Errorf("Close: %v", err)
	}
	if len(mem.afterUnmap) != 0 {
		t.Errorf("memory accessed after unmap: %v", mem.afterUnmap)
	}
}

// With input filtering on, Close is idempotent (a second Close used to send
// on the closed filter-loop channel and panic), and a filtered input fails
// after Close like every other access.
func TestGpioCloseTwiceWithFilter(t *testing.T) {
	gp := &GpIO{mem: newStubGpioMemory(), FilterInputsMs: 5}
	if err := gp.Setup(context.Background(), []string{"gpio|d_out|5", "gpio|d_in|6"}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	in, err := gp.GetDigitalInput("6")
	if err != nil {
		t.Fatalf("GetDigitalInput: %v", err)
	}
	if _, err := in.GetState(); err != nil {
		t.Fatalf("filtered GetState before Close: %v", err)
	}
	if err := gp.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := gp.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := in.GetState(); !errors.Is(err, errGpioClosed) {
		t.Errorf("filtered GetState after Close = %v, want errGpioClosed", err)
	}
}
