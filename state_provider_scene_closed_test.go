package swkit

import (
	"errors"
	"testing"

	"github.com/charmbracelet/log"
)

// AC9(c), control provider part (Q20, R12-F2): a scene closed by a reload
// after the provider looked it up returns a control error with no state and
// no scene_index acknowledgement, for a toggle and for a set; a selection
// followed by a step error is still acknowledged.
func TestScheduleAC9c_ProviderClosedSceneNotAcknowledged(t *testing.T) {
	newProvider := func(t *testing.T) (*SwKitProvider, *Scene, *failingDimmer) {
		t.Helper()
		dim := &failingDimmer{name: "Dim"}
		sc, err := NewScene(SceneConfig{Name: "S", Devices: []string{"Dim"}, States: []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:Dim"}},
			{Name: "Up", Actions: []string{"brightness_up:10:Dim"}},
		}}, resolverFrom(dim), log.New(nil))
		if err != nil {
			t.Fatal(err)
		}
		return NewStateProvider(&SwKit{scenes: []*Scene{sc}}), sc, dim
	}

	t.Run("closed", func(t *testing.T) {
		p, sc, dim := newProvider(t)
		sc.Close() // the reload closed it; the provider still resolves it
		res := p.ToggleDevice(0)
		if !errors.Is(res.Error, ErrSceneClosed) || res.SceneIndex != nil || res.NewState {
			t.Errorf("toggle of a closed scene = %+v, want ErrSceneClosed without acknowledgement", res)
		}
		for _, v := range []bool{true, false} {
			res = p.SetDevice(0, v)
			if !errors.Is(res.Error, ErrSceneClosed) || res.SceneIndex != nil || res.NewState {
				t.Errorf("set %v of a closed scene = %+v, want ErrSceneClosed without acknowledgement", v, res)
			}
		}
		if reads, sets := dim.calls(); reads+sets != 0 || sc.CurrentState() != 0 {
			t.Errorf("closed scene touched its device (%d reads, %d sets) or changed state", reads, sets)
		}
	})

	t.Run("step error acknowledged", func(t *testing.T) {
		p, sc, _ := newProvider(t)
		res := p.ToggleDevice(0)
		if res.Error != nil || res.SceneIndex == nil || *res.SceneIndex != 1 || !res.NewState {
			t.Errorf("toggle with a failing step = %+v, want scene_index 1 acknowledged", res)
		}
		if res = p.SetDevice(0, false); res.Error != nil || res.NewState {
			t.Errorf("set off = %+v", res)
		}
		if res = p.SetDevice(0, true); res.Error != nil || !res.NewState || sc.CurrentState() != 1 {
			t.Errorf("set on with a failing step = %+v (state %d), want acknowledged", res, sc.CurrentState())
		}
	})
}

// Review finding 8: a scene with only its state 0 is valid. Once closed (by
// a reload, after the provider resolved it), Set On must not be
// acknowledged by the single-state no-op; open, it stays the acknowledged
// no-op it was.
func TestScheduleAC9c_ProviderClosedSingleStateScene(t *testing.T) {
	newProvider := func(t *testing.T) (*SwKitProvider, *Scene, *failingDimmer) {
		t.Helper()
		dim := &failingDimmer{name: "Dim"}
		sc, err := NewScene(SceneConfig{Name: "S", Devices: []string{"Dim"}, States: []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:Dim"}},
		}}, resolverFrom(dim), log.New(nil))
		if err != nil {
			t.Fatal(err)
		}
		return NewStateProvider(&SwKit{scenes: []*Scene{sc}}), sc, dim
	}
	t.Run("closed", func(t *testing.T) {
		p, sc, dim := newProvider(t)
		sc.Close()
		for _, v := range []bool{true, false} {
			res := p.SetDevice(0, v)
			if !errors.Is(res.Error, ErrSceneClosed) || res.SceneIndex != nil || res.NewState {
				t.Errorf("set %v of a closed one-state scene = %+v, want ErrSceneClosed without acknowledgement", v, res)
			}
		}
		if res := p.ToggleDevice(0); !errors.Is(res.Error, ErrSceneClosed) || res.SceneIndex != nil || res.NewState {
			t.Errorf("toggle of a closed one-state scene = %+v, want ErrSceneClosed", res)
		}
		if reads, sets := dim.calls(); reads+sets != 0 || sc.CurrentState() != 0 {
			t.Errorf("closed scene touched its device (%d reads, %d sets) or changed state", reads, sets)
		}
	})
	t.Run("open", func(t *testing.T) {
		p, sc, _ := newProvider(t)
		if res := p.SetDevice(0, true); res.Error != nil || !res.NewState || sc.CurrentState() != 0 {
			t.Errorf("set on of an open one-state scene = %+v (state %d), want the acknowledged no-op", res, sc.CurrentState())
		}
	})
}
