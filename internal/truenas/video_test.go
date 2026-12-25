package truenas

import "testing"

// TestVideoModels checks that only TrueNAS 27 and later offer a video
// card. An older release refuses the field.
func TestVideoModels(t *testing.T) {
	for version, want := range map[string]int{
		"":                         0,
		"TrueNAS-SCALE-25.04.2.4":  0,
		"25.10.5":                  0,
		"26.0.0-BETA.1":            0,
		"27.0.1":                   3,
		"TrueNAS-SCALE-27.0.0-RC1": 3,
		"28.0":                     3,
	} {
		if got := VideoModels(version); len(got) != want || got == nil {
			t.Errorf("VideoModels(%q) = %v, want %d entries and no nil", version, got, want)
		}
	}
}
