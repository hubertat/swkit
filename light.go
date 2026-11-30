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

type LightConfig struct {
	Name           string
	DigitalOutName string
	DisableHomekit bool
	// AutoOffSeconds, when > 0, switches the device off this many seconds
	// after it was switched on (0 = never, max app.MaxAutoOffSeconds).
	AutoOffSeconds int `json:",omitzero"`
}

type Light struct {
	name           string
	disableHomekit bool
	isFaulty       atomic.Bool

	output       drivers.DigitalOutput
	withCallback bool
	logger       *log.Logger

	hk    *accessory.Lightbulb
	fault *characteristic.StatusFault
	lock  sync.Mutex
	// hkFence serialises the updates of hk's characteristics (see hkFence).
	hkFence hkFence

	// autoOff is the instance's auto-off controller, set by Setup before the
	// light can be commanded (nil when built outside Setup). Power commands
	// of a member go through it; otherwise they go straight to the output.
	autoOff *autoOffController
}

func NewLight(config LightConfig, dOut drivers.DigitalOutput, logger *log.Logger) *Light {
	logger.Debug("light created", "name", config.Name, "output", dOut.String())
	return &Light{
		name:           config.Name,
		disableHomekit: config.DisableHomekit,
		output:         dOut,
		logger:         logger,
		lock:           sync.Mutex{},
	}
}

func (li *Light) GetUniqueId() uint64 {
	hash := fnv.New64()
	hash.Write([]byte("Light_" + li.name))
	return hash.Sum64()
}

func (li *Light) InitHk() *accessory.A {
	if li.disableHomekit {
		li.logger.Debug("homekit disabled for light", "name", li.name)
		return nil
	}

	info := accessory.Info{
		Name:         li.name,
		SerialNumber: fmt.Sprintf("light:%s", li.output.String()),
	}
	li.hk = accessory.NewLightbulb(info)

	li.fault = characteristic.NewStatusFault()
	li.fault.SetValue(characteristic.StatusFaultNoFault)
	li.hk.Lightbulb.AddC(li.fault.C)

	li.hkFence.remote(li.hk.Lightbulb.On.C, func(v any) {
		if on, ok := v.(bool); ok {
			li.SetValue(on)
		}
	})

	// set callback to update on remote value change
	li.withCallback = li.output.SetOnStateUpdate(li.setHkOn) == nil

	state, err := li.output.GetState()
	if err == nil {
		li.setHkOn(state)
	}

	li.logger.Debug("homekit accessory initialized", "light", li.name, "withCallback", li.withCallback, "initialState", state)
	return li.hk.A
}

// setHkOn updates HomeKit's On from the hardware (driver state callback,
// Sync), inside the characteristic fence.
func (li *Light) setHkOn(on bool) {
	li.hkFence.local(func() { li.hk.Lightbulb.On.SetValue(on) })
}

// armHkFence: see hkFenced.
func (li *Light) armHkFence() {
	if li.hk != nil {
		li.hkFence.arm(li.hk.Lightbulb.On.C)
	}
}

// Name() returns an objects name
func (li *Light) Name() string {
	return li.name
}

// Sync() is called periodically by swkit managing server to sync from drivers io
// If subscribe model is available and used this should be skipped
// If there is no homekit, there is no internal state - skip. That includes a
// light whose accessory was never initialised (no HomeKit PIN configured, or
// a sync before StartHomeKit ran).
func (li *Light) Sync(force bool) (err error) {
	if li.disableHomekit || li.hk == nil {
		return nil
	}

	if li.withCallback && !force {
		if li.output.IsHealthy() {
			if li.isFaulty.Load() {
				li.logger.Debug("light health restored", "light", li.name)
			}
			li.fault.SetValue(characteristic.StatusFaultNoFault)
			li.isFaulty.Store(false)
		} else {
			if !li.isFaulty.Load() {
				li.logger.Debug("light became faulty", "light", li.name)
			}
			li.fault.SetValue(characteristic.StatusFaultGeneralFault)
			li.isFaulty.Store(true)
		}
		return nil
	}

	li.lock.Lock()
	defer li.lock.Unlock()

	onState, err := li.output.GetState()

	if err != nil {
		li.fault.SetValue(characteristic.StatusFaultGeneralFault)
		li.isFaulty.Store(true)
		li.logger.Debug("sync failed to get state", "light", li.name, "err", err)
		return errors.Wrap(err, "Sync failed on output.GetState()")
	}

	li.fault.SetValue(characteristic.StatusFaultNoFault)
	li.isFaulty.Store(false)

	if onState != li.hk.Lightbulb.On.Value() {
		li.logger.Debug("sync detected state mismatch, updating homekit", "light", li.name, "hwState", onState, "hkState", li.hk.Lightbulb.On.Value())
		li.setHkOn(onState)
	}

	return nil
}

// GetState reports the current on/off state from the digital output.
func (li *Light) GetState() (bool, error) {
	return li.output.GetState()
}

func (li *Light) SetValue(state bool) {
	_ = li.setValue(state)
}

// setValue is SetValue returning errAutoOffClosed when a member's command was
// refused (instance closing). Other errors are logged, not returned, as
// SetValue has always dropped them.
func (li *Light) setValue(state bool) error {
	li.logger.Debug("setting light value", "light", li.name, "state", state)
	if handled, err := li.autoOff.setPower(li, state); handled {
		return autoOffCommandResult(li.logger, li.name, err)
	}
	li.output.Set(state)
	return nil
}

func (li *Light) Toggle() {
	_ = li.toggle()
}

// toggle is Toggle returning errAutoOffClosed when refused (see setValue).
func (li *Light) toggle() error {
	if handled, err := li.autoOff.toggle(li); handled {
		return autoOffCommandResult(li.logger, li.name, err)
	}
	oldState, err := li.output.GetState()
	if err == nil {
		li.logger.Debug("toggling light", "light", li.name, "oldState", oldState, "newState", !oldState)
		li.SetValue(!oldState)
	} else {
		li.logger.Debug("toggle failed to get current state", "light", li.name, "err", err)
	}
	return nil
}

// powerWrite and rawPowerState make the light an autoOffMember; only the
// controller calls them.
func (li *Light) powerWrite(on bool) error     { return li.output.Set(on) }
func (li *Light) rawPowerState() (bool, error) { return li.output.GetState() }
