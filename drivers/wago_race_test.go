package drivers

import (
	"net"
	"sync"
	"testing"
	"time"

	"github.com/simonvetter/modbus"
)

// coilServer is a minimal Modbus TCP request handler holding a coil table.
type coilServer struct {
	mu    sync.Mutex
	coils [16]bool
}

func (cs *coilServer) HandleCoils(req *modbus.CoilsRequest) ([]bool, error) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if int(req.Addr)+int(req.Quantity) > len(cs.coils) {
		return nil, modbus.ErrIllegalDataAddress
	}
	if req.IsWrite {
		copy(cs.coils[req.Addr:], req.Args)
		return nil, nil
	}
	return append([]bool(nil), cs.coils[req.Addr:req.Addr+req.Quantity]...), nil
}

func (cs *coilServer) HandleDiscreteInputs(*modbus.DiscreteInputsRequest) ([]bool, error) {
	return nil, modbus.ErrIllegalFunction
}

func (cs *coilServer) HandleHoldingRegisters(*modbus.HoldingRegistersRequest) ([]uint16, error) {
	return nil, modbus.ErrIllegalFunction
}

func (cs *coilServer) HandleInputRegisters(*modbus.InputRegistersRequest) ([]uint16, error) {
	return nil, modbus.ErrIllegalFunction
}

// newWagoWithModbusServer returns a ready WagoIO with one digital output,
// connected to a local Modbus TCP server, so Set really writes a coil.
func newWagoWithModbusServer(t *testing.T) *WagoIO {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := l.Addr().String()
	l.Close()

	srv, err := modbus.NewServer(&modbus.ServerConfiguration{URL: "tcp://" + addr, Timeout: 5 * time.Second, MaxClients: 2}, &coilServer{})
	if err != nil {
		t.Fatalf("modbus server: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("modbus server start: %v", err)
	}
	t.Cleanup(func() { srv.Stop() })

	client, err := modbus.NewClient(&modbus.ClientConfiguration{URL: "tcp://" + addr, Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("modbus client: %v", err)
	}
	if err := client.Open(); err != nil {
		t.Fatalf("modbus client open: %v", err)
	}
	t.Cleanup(func() { client.Close() })

	wio := &WagoIO{
		client:       client,
		isReady:      true,
		totalDO:      1,
		outputStates: make([]bool, 1),
		lastPollOk:   time.Now(),
	}
	wio.outputs = []WagoDO{{driver: wio, index: 0}}
	return wio
}

// R9-F3: Light/Outlet InitHk registers the state callback while an
// auto-off expiry may already be writing to the output. Set reads the
// callback under the driver's mu, so registration takes it too. Run with
// -race.
func TestWagoStateCallbackRegistrationDuringWrite(t *testing.T) {
	wio := newWagoWithModbusServer(t)
	out, err := wio.GetDigitalOutput("0")
	if err != nil {
		t.Fatalf("GetDigitalOutput: %v", err)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 50; i++ {
			if err := out.Set(i%2 == 0); err != nil {
				t.Errorf("Set: %v", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		<-start
		for i := 0; i < 50; i++ {
			_ = out.SetOnStateUpdate(func(bool) {})
		}
	}()
	close(start)
	wg.Wait()

	// The callback registered last is the one a later write reports to.
	got := make(chan bool, 1)
	_ = out.SetOnStateUpdate(func(s bool) { got <- s })
	if err := out.Set(true); err != nil {
		t.Fatalf("Set: %v", err)
	}
	if s := <-got; !s {
		t.Error("callback reported false after Set(true)")
	}
}
