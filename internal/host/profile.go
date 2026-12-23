package host

import (
	"errors"
	"fmt"
	"math"
	"os"

	"gopkg.in/yaml.v2"
)

type Profile struct {
	RowsPerBeat    int  `yaml:"rows_per_beat"`
	RowsPerMeasure int  `yaml:"rows_per_measure"`
	LegacyPPQ      bool `yaml:"legacy_ppq"`
	Devices        map[string]string
	Clock          string
	ClockInput     string `yaml:"clock_input"`
	ClockLoss      string `yaml:"clock_loss"`
	Strict         bool
	Routes         map[string]Route
	Slots          map[uint32]string
	Overrides      map[uint32]string
	Instruments    map[int]uint32
	Plugins        map[string]string
}

func ReadProfiles(path string) (map[string]Profile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var profiles map[string]Profile
	if err := yaml.UnmarshalStrict(raw, &profiles); err != nil {
		return nil, err
	}

	for name, profile := range profiles {
		if err := profile.validate(); err != nil {
			return nil, fmt.Errorf("profile %q: %w",
				name,
				err)
		}
	}

	return profiles, nil
}

func (profile Profile) validate() error {
	if profile.RowsPerBeat < 0 || profile.RowsPerBeat > 1024 || profile.RowsPerMeasure < 0 || profile.RowsPerMeasure > 65536 {
		return errors.New("invalid rows per beat or measure")
	}

	beat := profile.RowsPerBeat
	if beat == 0 {
		beat = 4
	}

	if profile.RowsPerMeasure%beat != 0 {
		return errors.New("rows_per_measure must contain whole beats")
	}

	switch profile.Clock {
	case "", "independent", "leader":
	case "follower":
		if profile.ClockInput == "" {
			return errors.New("follower requires clock_input")
		}

	default:
		return fmt.Errorf("unknown clock mode %q",
			profile.Clock)
	}

	if profile.ClockLoss != "" && profile.ClockLoss != "pause" && profile.ClockLoss != "free-run" {
		return errors.New("clock_loss must be pause or free-run")
	}

	for _, entries := range []map[uint32]string{profile.Slots, profile.Overrides} {
		for slot, name := range entries {
			if _, ok := profile.Routes[name]; slot == 0 || slot > 250 || !ok || name == "" {
				return fmt.Errorf("invalid slot %d or route %q",
					slot,
					name)
			}
		}
	}

	for id, name := range profile.Plugins {
		if _, ok := profile.Routes[name]; !ok || len(id) != 4 {
			return fmt.Errorf("invalid plugin mapping %q",
				id)
		}
	}

	for saved, name := range profile.Devices {
		if _, ok := profile.Routes[name]; !ok || saved == "" {
			return fmt.Errorf("invalid MIDI device mapping %q",
				saved)
		}
	}

	for instrument, slot := range profile.Instruments {
		if instrument <= 0 || profile.Slots[slot] == "" && profile.Overrides[slot] == "" {
			return fmt.Errorf("instrument %d requires a mapped slot",
				instrument)
		}
	}

	for name, route := range profile.Routes {
		if name == "" {
			return errors.New("a route requires a nonempty name")
		}

		if route.JACK != nil {
			if route.Plugin != nil {
				return errors.New("JACK and VST2 require separate slots")
			}

			if err := route.JACK.validate(route); err != nil {
				return err
			}
		}

		if route.Audio != nil {
			if err := route.Audio.validate(); err != nil {
				return fmt.Errorf("route %q: %w",
					name,
					err)
			}

			if route.Plugin != nil {
				return errors.New("native and external audio require separate slots")
			}
		}

		if route.Plugin != nil && (route.OSC != nil || route.Input != "" || route.Output != "") {
			return fmt.Errorf("ambiguous native and external route %q",
				name)
		}

		if route.OSC != nil {
			for parameter := range route.OSC.Mappings {
				if _, exists := route.Controls[parameter]; exists {
					return fmt.Errorf("duplicate MIDI and OSC mapping for parameter %d",
						parameter)
				}
			}
		}

		if route.Channel > 16 || !(math.Abs(route.Latency) <= 10) {
			return fmt.Errorf("invalid channel or latency on %q",
				name)
		}

		for parameter, cc := range route.Controls {
			if parameter < 0 || cc >= 120 {
				return fmt.Errorf("invalid CC mapping on %q",
					name)
			}
		}

		if profile.Clock == "follower" && route.Output == profile.ClockInput {
			return fmt.Errorf("MIDI feedback to clock input %q",
				route.Output)
		}
	}

	return nil
}
