package swkit

import (
	"fmt"
	"hash/fnv"
	"sync"
	"sync/atomic"

	"github.com/brutella/hap/accessory"
	"github.com/brutella/hap/characteristic"
	"github.com/charmbracelet/log"
	drivers "github.com/hubertat/swkit/drivers"
	"github.com/pkg/errors"
)

type OutletConfig struct {
	Name           string
	DigitalOutName string
	DisableHomekit bool
	// AutoOffSeconds, when > 0, switches the device off this many seconds
	// after it was switched on (0 = never, max app.MaxAutoOffSeconds).
	AutoOffSeconds int `json:",omitzero"`
}

type Outlet struct {
	name           string
	disableHomekit bool
	isFaulty       atomic.Bool

	output       drivers.DigitalOutput
	withCallback bool
	logger       *log.Logger

	hk    *accessory.Outlet
	fault *characteristic.StatusFault
	// hkFence serialises the updates of hk's characteristics (see hkFence).
	hkFence hkFence

	lock sync.Mutex

	// autoOff: see Light.autoOff.
	autoOff *autoOffController
}

func NewOutlet(config OutletConfig, dOut drivers.DigitalOutput, logger *log.Logger) *Outlet {
	logger.Debug("outlet created", "name", config.Name, "output", dOut.String())
	return &Outlet{
		name:           config.Name,
		disableHomekit: config.DisableHomekit,
		output:         dOut,
		logger:         logger,
		lock:           sync.Mutex{},
	}
}

// Name returns the name of the outlet object
func (ou *Outlet) Name() string {
	return ou.name
}

func (ou *Outlet) GetUniqueId() uint64 {
	hash := fnv.New64()
	hash.Write([]byte("Outlet_" + ou.name))
	return hash.Sum64()
}

func (ou *Outlet) InitHk() *accessory.A {
	if ou.disableHomekit {
		ou.logger.Debug("homekit disabled for outlet", "name", ou.name)
		return nil
	}

	info := accessory.Info{
		Name:         ou.name,
		SerialNumber: fmt.Sprintf("outlet:%s", ou.output.String()),
	}
	ou.hk = accessory.NewOutlet(info)

	ou.fault = characteristic.NewStatusFault()
	ou.fault.SetValue(characteristic.StatusFaultNoFault)
	ou.hk.Outlet.AddC(ou.fault.C)

	ou.hkFence.remote(ou.hk.Outlet.On.C, func(v any) {
		if on, ok := v.(bool); ok {
			ou.SetValue(on)
		}
	})

	ou.withCallback = ou.output.SetOnStateUpdate(ou.setHkOn) == nil

	ou.logger.Debug("homekit accessory initialized", "outlet", ou.name, "withCallback", ou.withCallback)
	return ou.hk.A
}

// setHkOn updates HomeKit's On from the hardware (driver state callback,
// Sync), inside the characteristic fence.
func (ou *Outlet) setHkOn(on bool) {
	ou.hkFence.local(func() { ou.hk.Outlet.On.SetValue(on) })
}

// armHkFence: see hkFenced.
func (ou *Outlet) armHkFence() {
	if ou.hk != nil {
		ou.hkFence.arm(ou.hk.Outlet.On.C)
	}
}

// Sync reconciles HomeKit with the output. Without an initialised accessory
// (HomeKit disabled, no PIN configured, or before StartHomeKit ran) there is
// nothing to sync.
func (ou *Outlet) Sync(force bool) error {
	if ou.disableHomekit || ou.hk == nil {
		return nil
	}

	if ou.withCallback && !force {
		if ou.output.IsHealthy() {
			if ou.isFaulty.Load() {
				ou.logger.Debug("outlet health restored", "outlet", ou.name)
			}
			ou.isFaulty.Store(false)
			ou.fault.SetValue(characteristic.StatusFaultNoFault)
		} else {
			if !ou.isFaulty.Load() {
				ou.logger.Debug("outlet became faulty", "outlet", ou.name)
			}
			ou.isFaulty.Store(true)
			ou.fault.SetValue(characteristic.StatusFaultGeneralFault)
		}
		return nil
	}

	ou.lock.Lock()
	defer ou.lock.Unlock()

	onState, err := ou.output.GetState()
	if err != nil {
		ou.fault.SetValue(characteristic.StatusFaultGeneralFault)
		ou.isFaulty.Store(true)
		ou.logger.Debug("sync failed to get state", "outlet", ou.name, "err", err)
		return errors.Wrap(err, "Sync failed for Outlet, GetState failed")
	}

	ou.fault.SetValue(characteristic.StatusFaultNoFault)
	ou.isFaulty.Store(false)

	if onState != ou.hk.Outlet.On.Value() {
		ou.logger.Debug("sync detected state mismatch, updating homekit", "outlet", ou.name, "hwState", onState, "hkState", ou.hk.Outlet.On.Value())
		ou.setHkOn(onState)
	}

	return nil
}

// GetState reports the current on/off state from the digital output.
func (ou *Outlet) GetState() (bool, error) {
	return ou.output.GetState()
}

func (ou *Outlet) SetValue(state bool) {
	_ = ou.setValue(state)
}

// setValue: see Light.setValue.
func (ou *Outlet) setValue(state bool) error {
	ou.logger.Debug("setting outlet value", "outlet", ou.name, "state", state)
	if handled, err := ou.autoOff.setPower(ou, state); handled {
		return autoOffCommandResult(ou.logger, ou.name, err)
	}
	ou.output.Set(state)
	return nil
}

func (ou *Outlet) Toggle() {
	_ = ou.toggle()
}

// toggle: see Light.toggle.
func (ou *Outlet) toggle() error {
	if handled, err := ou.autoOff.toggle(ou); handled {
		return autoOffCommandResult(ou.logger, ou.name, err)
	}
	oldState, err := ou.output.GetState()
	if err != nil {
		ou.logger.Debug("toggle failed to get current state", "outlet", ou.name, "err", err)
		return nil
	}
	ou.logger.Debug("toggling outlet", "outlet", ou.name, "oldState", oldState, "newState", !oldState)
	ou.SetValue(!oldState)
	return nil
}

// powerWrite and rawPowerState: see Light.
func (ou *Outlet) powerWrite(on bool) error     { return ou.output.Set(on) }
func (ou *Outlet) rawPowerState() (bool, error) { return ou.output.GetState() }
