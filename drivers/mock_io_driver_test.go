package drivers

import (
	"context"
	"io"
	"sync"
	"testing"
)

func assertBools(t testing.TB, got, want bool) {
	t.Helper()

	if got != want {
		t.Errorf("got %v want %v", got, want)
	}
}

func assertUint16Slices(t testing.TB, got, want []uint16) {
	t.Helper()

	if len(got) != len(want) {
		t.Errorf("len(got) = %d len(want) = %d", len(got), len(want))
		return
	}

	for key, val := range got {
		if want[key] != val {
			t.Errorf("for key [%d] got: %d want: %d", key, val, want[key])
		}
	}
}

func TestMockInputGetState(t *testing.T) {
	inEnabled := MockInput{State: true}
	inDisabled := MockInput{State: false}

	state, _ := inEnabled.GetState()
	if state != true {
		t.Error("MockInput GetState failed")
	}

	state, _ = inDisabled.GetState()
	if state != false {
		t.Error("MockInput GetState failed")
	}
}

func TestMockOutputGetState(t *testing.T) {
	outEnabled := MockOutput{state: true}
	outDisable := MockOutput{state: false}

	stateTrue, _ := outEnabled.GetState()
	stateFalse, _ := outDisable.GetState()

	if stateTrue != true || stateFalse != false {
		t.Error("MockOutput GetState failed")
	}
}

func TestMockOutputSetState(t *testing.T) {
	out := MockOutput{}

	want := true
	out.Set(want)
	got, _ := out.GetState()
	assertBools(t, got, want)

	want = false
	out.Set(want)
	got, _ = out.GetState()
	assertBools(t, got, want)

	want = true
	out.Set(want)
	got, _ = out.GetState()
	assertBools(t, got, want)
}

func TestMockIoSetup(t *testing.T) {
	md := MockIoDriver{}

	ctx := context.Background()

	want := false
	got := md.IsReady()
	assertBools(t, got, want)

	md.SetupIO(ctx, []string{"1", "3", "5"}, []string{"2", "4"})
	want = true
	got = md.IsReady()
	assertBools(t, got, want)
}

func TestMockIoGetAllIo(t *testing.T) {
	md := MockIoDriver{}
	ctx := context.Background()

	outputs := []string{"2", "4"}
	inputs := []string{"1", "3", "5"}
	md.SetupIO(ctx, inputs, outputs)

	ins, outs := md.GetAllIo()
	for _, val := range ins {
		found := false
		for _, input := range inputs {
			if val == input {
				found = true
			}
		}

		if !found {
			t.Errorf("insput: %s not found in returned ios", val)
		}
	}

	for _, val := range outs {
		found := false
		for _, output := range outputs {
			if val == output {
				found = true
			}
		}

		if !found {
			t.Errorf("output: %s not found in returned ios", val)
		}
	}

}

func TestMockIoGetUniqueId(t *testing.T) {
	md := MockIoDriver{}

	got := md.GetUniqueId(3)
	want := uint64(0xABCDEF03)

	if got != want {
		t.Errorf("got: %X want: %X", got, want)
	}
}

func TestMockGetOutput(t *testing.T) {
	md := MockIoDriver{}
	ctx := context.Background()
	md.SetupIO(ctx, []string{"1", "3"}, []string{"2", "Xy"})

	output, err := md.GetOutput("2")
	if err != nil {
		t.Errorf("GetOutput returned err: %v", err)
	}

	want := true
	output.Set(want)
	got, _ := output.GetState()
	assertBools(t, got, want)

	anotherOut, _ := md.GetOutput("Xy")
	got, _ = anotherOut.GetState()
	assertBools(t, got, false) // initial state is false, anotherOut was never Set

	want = false
	output.Set(want)
	got, _ = output.GetState()
	assertBools(t, got, want)
}

// Mock outputs are read and written from several goroutines at once (the
// sync ticker, the state provider, commands, the auto-off observer). Run
// with -race.
func TestMockOutputsConcurrentAccess(t *testing.T) {
	md := &MockIoDriver{}
	if err := md.Setup(context.Background(), []string{"mock_driver|d_out|1"}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	dOut, err := md.GetDigitalOutput("1")
	if err != nil {
		t.Fatalf("GetDigitalOutput: %v", err)
	}
	aOut, err := md.GetAnalogOutput("2")
	if err != nil {
		t.Fatalf("GetAnalogOutput: %v", err)
	}

	var wg sync.WaitGroup
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				if w%2 == 0 {
					_ = dOut.Set(i%2 == 0)
					_ = aOut.Set(i)
				} else {
					_, _ = dOut.GetState()
					_, _ = aOut.GetState()
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		md.MonitorStateChanges(io.Discard)
	}()
	wg.Wait()
}
