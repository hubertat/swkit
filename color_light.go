package swkit

import (
	"errors"
	"fmt"
	"hash/fnv"
	"sync"
	"sync/atomic"

	"github.com/brutella/hap/accessory"
	"github.com/brutella/hap/characteristic"
	"github.com/charmbracelet/log"
	drivers "github.com/hubertat/swkit/drivers"
)

type ColorLightConfig struct {
	Name           string
	DigitalOutName string
	RgbwOutName    string
	DisableHomekit bool
	// AutoOffSeconds, when > 0, switches the device off this many seconds
	// after it was switched on (0 = never, max app.MaxAutoOffSeconds).
	AutoOffSeconds int `json:",omitzero"`
}

type ColorLight struct {
	name           string
	disableHomekit bool
	isFaulty       atomic.Bool

	onDigitalOut drivers.DigitalOutput
	rgbwOut      drivers.RgbwOutput
	logger       *log.Logger

	hk    *accessory.ColoredLightbulb
	fault *characteristic.StatusFault
	// hkFence serialises the updates of hk's characteristics (see hkFence).
	hkFence hkFence

	lock sync.Mutex

	// autoOff: see Light.autoOff.
	autoOff *autoOffController
}

func NewColorLight(config ColorLightConfig, dOut drivers.DigitalOutput, rgbwOut drivers.RgbwOutput, logger *log.Logger) *ColorLight {
	logger.Debug("color light created", "name", config.Name, "digitalOut", dOut.String(), "rgbwOut", rgbwOut.String())
	return &ColorLight{
		name:           config.Name,
		disableHomekit: config.DisableHomekit,
		lock:           sync.Mutex{},
		logger:         logger,
		onDigitalOut:   dOut,
		rgbwOut:        rgbwOut,
	}
}

// Name returns the name of the color light object
func (cl *ColorLight) Name() string {
	return cl.name
}

func (cl *ColorLight) GetUniqueId() uint64 {
	hash := fnv.New64()
	hash.Write([]byte("ColorLight_" + cl.name))
	return hash.Sum64()
}

func (cl *ColorLight) InitHk() *accessory.A {
	if cl.disableHomekit {
		cl.logger.Debug("homekit disabled for color light", "name", cl.name)
		return nil
	}

	info := accessory.Info{
		Name:         cl.name,
		SerialNumber: fmt.Sprintf("color_light:%s:%s", cl.onDigitalOut.String(), cl.rgbwOut.String()),
	}
	cl.hk = accessory.NewColoredLightbulb(info)

	cl.fault = characteristic.NewStatusFault()
	cl.fault.SetValue(characteristic.StatusFaultNoFault)
	cl.hk.Lightbulb.AddC(cl.fault.C)

	lb := cl.hk.Lightbulb
	cl.hkFence.remote(lb.On.C, func(v any) {
		if on, ok := v.(bool); ok {
			cl.SetValue(on)
		}
	})
	cl.hkFence.remote(lb.Brightness.C, func(v any) {
		if pct, ok := v.(int); ok {
			cl.updateBrightness(pct)
		}
	})
	cl.hkFence.remote(lb.Hue.C, func(v any) {
		if hue, ok := v.(float64); ok {
			cl.updateHue(hue)
		}
	})
	cl.hkFence.remote(lb.Saturation.C, func(v any) {
		if sat, ok := v.(float64); ok {
			cl.updateSaturation(sat)
		}
	})

	cl.logger.Debug("homekit accessory initialized", "colorLight", cl.name)
	return cl.hk.A
}

// armHkFence: see hkFenced.
func (cl *ColorLight) armHkFence() {
	if cl.hk != nil {
		lb := cl.hk.Lightbulb
		cl.hkFence.arm(lb.On.C, lb.Brightness.C, lb.Hue.C, lb.Saturation.C)
	}
}

// updateBrightness is called when Brightness state is changed by some kind of controller device
// brightness between 0 and 100
func (cl *ColorLight) updateBrightness(newBrightness int) {
	hue := cl.hk.Lightbulb.Hue.Value()
	saturation := cl.hk.Lightbulb.Saturation.Value()

	r, g, b, w := rgbToRgbw(hsvToRgb(hue, saturation, newBrightness))
	_ = cl.writeRgbw(r, g, b, w)
}

// updateHue is called when Hue state is changed by some kind of controller device
// hue in degrees 0° to 360°
func (cl *ColorLight) updateHue(newHue float64) {
	saturation := cl.hk.Lightbulb.Saturation.Value()
	brightness := cl.hk.Lightbulb.Brightness.Value()

	r, g, b, w := rgbToRgbw(hsvToRgb(newHue, saturation, brightness))
	_ = cl.writeRgbw(r, g, b, w)
}

// updateSaturation is called when Saturation state is changed by some kind of controller device
// saturation between 0° and 360°
func (cl *ColorLight) updateSaturation(newSaturation float64) {
	hue := cl.hk.Lightbulb.Hue.Value()
	brightness := cl.hk.Lightbulb.Brightness.Value()

	r, g, b, w := rgbToRgbw(hsvToRgb(hue, newSaturation, brightness))
	_ = cl.writeRgbw(r, g, b, w)
}

// writeRgbw writes the colour output. It is separate from the power output,
// so the write is made outside the auto-off slot. On an auto-off member it
// is admitted against the controller first (refused, with no driver call,
// once the instance is closing; counted in flight for its bounded drain
// otherwise); once it has succeeded, a running auto-off period is restarted
// (Q4). It returns errAutoOffClosed when refused.
func (cl *ColorLight) writeRgbw(r, g, b, w uint8) error {
	managed, err := cl.autoOff.admitSecondary(cl)
	if err != nil {
		return autoOffCommandResult(cl.logger, cl.name, err)
	}
	err = cl.rgbwOut.Set(r, g, b, w)
	if managed {
		cl.autoOff.done()
	}
	if err != nil {
		return nil // dropped, as before
	}
	cl.autoOff.touch(cl)
	return nil
}

// Sync() is called periodically by swkit managing server to sync from drivers io
// If subscribe model is available and used this should be skipped
// If there is no homekit, there is no internal state - skip
func (cl *ColorLight) Sync(force bool) (err error) {
	if cl.hk == nil {
		return nil
	}

	cl.lock.Lock()
	defer cl.lock.Unlock()

	onState, onErr := cl.onDigitalOut.GetState()
	r, g, b, w, rgbwErr := cl.rgbwOut.GetState()
	// brighntess, briErr := cl.brightnessOut.GetState()
	var briErr error
	if onErr != nil || rgbwErr != nil || briErr != nil {
		err = errors.Join(errors.New("failed to get one of ColorLight io values: On, rgbw, Brighntess"), onErr, rgbwErr, briErr)
		cl.isFaulty.Store(true)
		cl.fault.SetValue(characteristic.StatusFaultGeneralFault)
		return
	}

	cl.isFaulty.Store(false)
	cl.fault.SetValue(characteristic.StatusFaultNoFault)

	// briInMin, briInMax := cl.brightnessOut.GetMinMax()
	// briOut := convertIntRange(brighntess, briInMin, briInMax, 0, 100)

	h, s, v := rgbToHsv(rgbwToRgb(r, g, b, w))
	cl.hkFence.local(func() {
		cl.hk.Lightbulb.On.SetValue(onState)
		cl.hk.Lightbulb.Hue.SetValue(h)
		cl.hk.Lightbulb.Saturation.SetValue(s)
		cl.hk.Lightbulb.Brightness.SetValue(v)
	})

	return nil
}

// GetState reports the current on/off state from the digital output.
func (cl *ColorLight) GetState() (bool, error) {
	return cl.onDigitalOut.GetState()
}

func (cl *ColorLight) SetValue(state bool) {
	_ = cl.setValue(state)
}

// setValue: see Light.setValue.
func (cl *ColorLight) setValue(state bool) error {
	cl.logger.Debug("setting color light value", "colorLight", cl.name, "state", state)
	if handled, err := cl.autoOff.setPower(cl, state); handled {
		return autoOffCommandResult(cl.logger, cl.name, err)
	}
	cl.onDigitalOut.Set(state)
	return nil
}

// powerWrite and rawPowerState: see Light.
func (cl *ColorLight) powerWrite(on bool) error     { return cl.onDigitalOut.Set(on) }
func (cl *ColorLight) rawPowerState() (bool, error) { return cl.onDigitalOut.GetState() }

func (cl *ColorLight) Toggle() {
	_ = cl.toggle()
}

// toggle: see Light.toggle.
func (cl *ColorLight) toggle() error {
	if handled, err := cl.autoOff.toggle(cl); handled {
		return autoOffCommandResult(cl.logger, cl.name, err)
	}
	currentState, err := cl.onDigitalOut.GetState()
	if err == nil {
		cl.logger.Debug("toggling color light", "colorLight", cl.name, "oldState", currentState, "newState", !currentState)
		cl.SetValue(!currentState)
	} else {
		cl.logger.Debug("toggle failed to get current state", "colorLight", cl.name, "err", err)
	}
	return nil
}
