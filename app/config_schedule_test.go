package app

import (
	"reflect"
	"testing"
)

// CHG-002 step 1: EditableConfig.Clone deep-copies schedules, their Days
// and the Location; NormalizeEditableConfig normalises entries and drops an
// empty Location.
func TestEditableConfigCloneDeepCopiesSchedulesAndLocation(t *testing.T) {
	lat, lon := 52.0, 21.0
	c := EditableConfig{
		Location: &Location{Latitude: &lat, Longitude: &lon},
		Scenes: []SceneEditConfig{{
			Name: "S",
			States: []SceneStateEditConfig{{
				Name:      "On",
				Schedules: []ScheduleEntry{{At: "06:00", Days: []string{"Mon"}}, {At: "07:00", Days: []string{}}},
			}},
		}},
	}
	out := c.Clone()
	if !reflect.DeepEqual(out, c) {
		t.Fatalf("clone differs: %+v", out)
	}
	out.Scenes[0].States[0].Schedules[0].Days[0] = "Tue"
	out.Scenes[0].States[0].Schedules[0].At = "08:00"
	*out.Location.Latitude = 1
	if c.Scenes[0].States[0].Schedules[0].Days[0] != "Mon" || c.Scenes[0].States[0].Schedules[0].At != "06:00" || *c.Location.Latitude != 52 {
		t.Fatal("clone aliases the original")
	}
	if d := out.Scenes[0].States[0].Schedules[1].Days; d == nil || len(d) != 0 {
		t.Fatalf("empty Days became %#v", d)
	}
}

func TestNormalizeEditableConfigSchedules(t *testing.T) {
	c := EditableConfig{
		Location: &Location{},
		Scenes: []SceneEditConfig{{States: []SceneStateEditConfig{{
			Schedules: []ScheduleEntry{{At: " Sunset-30M ", Days: []string{" fri"}, Date: " "}},
		}}}},
	}
	NormalizeEditableConfig(&c)
	if c.Location != nil {
		t.Errorf("empty Location kept: %+v", c.Location)
	}
	want := ScheduleEntry{At: "sunset-30m", Days: []string{"Fri"}}
	if got := c.Scenes[0].States[0].Schedules[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("normalised entry = %+v, want %+v", got, want)
	}
}
