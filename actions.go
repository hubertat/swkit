package swkit

import (
	"errors"
	"fmt"
)

// brightnessAdjuster is implemented by devices whose relative brightness
// change must be one command (DimmableLight). It returns an error wrapping
// errBrightnessRead when the current level could not be read.
type brightnessAdjuster interface {
	adjustBrightness(delta int) error
}

// applyVerb executes a single action verb against a resolved Controllable
// device. It is the one dispatcher shared by scenes and button controls, so the
// meaning of each verb is defined in exactly one place.
//
// Verbs: on, off, toggle, brightness, brightness_up, brightness_down. The
// brightness family requires the device to implement Dimmable; level is the
// target percentage for "brightness" and the step for the relative verbs.
func applyVerb(dev Controllable, verb string, level int) error {
	switch verb {
	case "on":
		dev.SetValue(true)
	case "off":
		dev.SetValue(false)
	case "toggle":
		dev.Toggle()
	case "brightness":
		d, ok := dev.(Dimmable)
		if !ok {
			return fmt.Errorf("device %s does not support brightness", dev.Name())
		}
		d.SetBrightness(level)
	case "brightness_up", "brightness_down":
		d, ok := dev.(Dimmable)
		if !ok {
			return fmt.Errorf("device %s does not support brightness", dev.Name())
		}
		if verb == "brightness_down" {
			level = -level
		}
		if adj, ok := dev.(brightnessAdjuster); ok {
			// Read, compute and write as one command where the device needs
			// that (an analog-only auto-off member, R11-F2).
			if err := adj.adjustBrightness(level); errors.Is(err, errBrightnessRead) {
				return fmt.Errorf("device %s: %w", dev.Name(), err)
			}
			return nil
		}
		cur, err := d.GetBrightness()
		if err != nil {
			return fmt.Errorf("device %s: read brightness: %w", dev.Name(), err)
		}
		d.SetBrightness(cur + level) // SetBrightness clamps to 0-100
	default:
		return fmt.Errorf("unknown action %q for device %s", verb, dev.Name())
	}
	return nil
}
