package swkit

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// testClock is a manually advanced clock for the fakes' self-tests.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func newTestClock() *testClock {
	return &testClock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestFakeOutputLag(t *testing.T) {
	clk := newTestClock()
	out := newFakeDigitalOutput("fake|d_out|1", false)
	out.SetClock(clk.Now)
	out.SetLag(2 * time.Second)

	if err := out.Set(true); err != nil {
		t.Fatal(err)
	}
	if on, _ := out.GetState(); on {
		t.Error("reading should still be off inside the lag")
	}
	clk.Advance(2 * time.Second)
	if on, _ := out.GetState(); !on {
		t.Error("reading should be on once the lag passed")
	}

	out.SetHardware(false) // wall switch
	if on, _ := out.GetState(); !on {
		t.Error("outside change should also lag")
	}
	out.Flush()
	if on, _ := out.GetState(); on {
		t.Error("Flush should make readings current")
	}
	if got := out.Writes(); len(got) != 1 || !got[0].Value {
		t.Errorf("Writes = %v, want one on write (SetHardware is not a write)", got)
	}
}

func TestFakeOutputWagoStylePolling(t *testing.T) {
	clk := newTestClock()
	start := clk.Now()
	out := newFakeDigitalOutput("fake|d_out|1", false)
	out.SetClock(clk.Now)
	out.SetPolling(start, 20*time.Second, time.Second)

	if _, err := out.GetState(); err != nil {
		t.Fatalf("reading right after a poll: %v", err)
	}
	clk.Advance(1500 * time.Millisecond)
	if _, err := out.GetState(); err == nil {
		t.Error("reading 1.5 s after a poll should be stale")
	}
	out.SetHardware(true)
	clk.Advance(18500 * time.Millisecond) // t = 20 s: next poll
	if on, err := out.GetState(); err != nil || !on {
		t.Errorf("reading at the next poll = (%v, %v), want (true, nil)", on, err)
	}
	// A change after the poll is not seen until the poll after it.
	clk.Advance(500 * time.Millisecond)
	out.SetHardware(false)
	if on, err := out.GetState(); err != nil || !on {
		t.Errorf("reading inside validity = (%v, %v), want the polled (true, nil)", on, err)
	}
}

func TestFakeOutputSkipEqualAndErrors(t *testing.T) {
	out := newFakeDigitalOutput("fake|d_out|1", false)
	out.SetLag(time.Hour) // the reading stays off
	out.SetSkipEqualToReading(true)

	if err := out.Set(true); err != nil {
		t.Fatal(err)
	}
	// The hardware is on but the cached reading says off, so an off is
	// skipped as "already off" (Grenton's stale-cache case, Q14).
	if err := out.Set(false); err != nil {
		t.Fatal(err)
	}
	if !out.Hardware() || out.Calls() != 2 || len(out.Writes()) != 1 {
		t.Errorf("hardware=%v calls=%d writes=%v, want the off skipped", out.Hardware(), out.Calls(), out.Writes())
	}

	boom := errors.New("boom")
	out.SetWriteError(boom)
	if err := out.Set(false); !errors.Is(err, boom) {
		t.Errorf("Set with write error = %v", err)
	}
	out.SetReadError(boom)
	if _, err := out.GetState(); !errors.Is(err, boom) || out.IsHealthy() {
		t.Errorf("GetState with read error = %v, healthy=%v", err, out.IsHealthy())
	}
}

func TestFakeOutputBlocking(t *testing.T) {
	out := newFakeAnalogOutput("fake|a_out|1", 0, 100, 10)

	wg := out.BlockNextWrite()
	done := make(chan error, 1)
	go func() { done <- out.Set(60) }()
	<-wg.Entered()
	if v, _ := out.GetState(); v != 10 {
		t.Errorf("blocked write took effect early: %d", v)
	}
	wg.Release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if v, _ := out.GetState(); v != 60 {
		t.Errorf("released write not applied: %d", v)
	}

	rg := out.BlockNextRead()
	got := make(chan int, 1)
	go func() { v, _ := out.GetState(); got <- v }()
	<-rg.Entered()
	if err := out.Set(0); err != nil { // the read was sampled before this
		t.Fatal(err)
	}
	rg.Release()
	if v := <-got; v != 60 {
		t.Errorf("blocked read returned %d, want the value sampled when it was called (60)", v)
	}
}

// The fakes are used from many goroutines at once. Run with -race.
func TestFakeOutputsConcurrent(t *testing.T) {
	d := newFakeDigitalOutput("fake|d_out|1", false)
	a := newFakeAnalogOutput("fake|a_out|1", 0, 100, 0)
	c := newFakeRgbwOutput("fake|rgbw_out|1")
	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = d.Set(i%2 == 0)
				_, _ = d.GetState()
				_ = a.Set(i)
				_, _ = a.GetState()
				_ = c.Set(uint8(i), 0, 0, uint8(w))
				_, _, _, _, _ = c.GetState()
				d.SetHardware(true)
				_ = d.Writes()
			}
		}(w)
	}
	wg.Wait()
}

// In skip-equal mode a Set fails when the cached reading fails, as Grenton's
// Set fails when its own GetState does.
func TestFakeOutputSkipEqualFailsOnReadError(t *testing.T) {
	out := newFakeDigitalOutput("fake|d_out|1", false)
	out.SetSkipEqualToReading(true)
	boom := errors.New("boom")
	out.SetReadError(boom)
	if err := out.Set(true); !errors.Is(err, boom) {
		t.Fatalf("Set with failing read in skip-equal mode = %v, want the read error", err)
	}
	if out.Hardware() || len(out.Writes()) != 0 {
		t.Errorf("failed Set changed the hardware: %v %v", out.Hardware(), out.Writes())
	}
}

// IsHealthy neither takes a read gate nor counts as a read.
func TestFakeOutputIsHealthyLeavesReadGate(t *testing.T) {
	out := newFakeDigitalOutput("fake|d_out|1", true)
	g := out.BlockNextRead()
	if !out.IsHealthy() {
		t.Fatal("IsHealthy = false")
	}
	if out.Reads() != 0 {
		t.Errorf("IsHealthy counted as a read: %d", out.Reads())
	}
	done := make(chan bool, 1)
	go func() { v, _ := out.GetState(); done <- v }()
	<-g.Entered() // the gate is still there for the next GetState
	g.Release()
	if !<-done {
		t.Error("GetState after release = false")
	}
}

func TestFakeOutputLagAndPollingDoNotCombine(t *testing.T) {
	mustPanic := func(name string, f func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s did not panic", name)
			}
		}()
		f()
	}
	a := newFakeDigitalOutput("fake|d_out|1", false)
	a.SetLag(time.Second)
	mustPanic("SetPolling after SetLag", func() { a.SetPolling(time.Time{}, time.Second, time.Second) })
	b := newFakeDigitalOutput("fake|d_out|2", false)
	b.SetPolling(time.Time{}, time.Second, time.Second)
	mustPanic("SetLag while polling", func() { b.SetLag(time.Second) })
}
