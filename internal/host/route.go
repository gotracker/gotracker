package host

import (
	"fmt"

	"github.com/gotracker/gotracker/internal/vst"
)

type Route struct {
	JACK          *JACKConfig
	Audio         *AudioRoute
	OSC           *OSCConfig
	Plugin        *vst.Approval
	Approved      bool
	Input, Output string
	Channel       byte
	Latency       float64
	Timing        bool
	Controls      map[int]byte
}

func (route Route) Capabilities() string {
	if route.Plugin != nil {
		return fmt.Sprintf("VST2 state, programs and parameters; proxy=%t editor=%t",
			route.Plugin.Proxy,
			route.Plugin.Editor)
	}

	mode, parameters := "none", 0
	programs := route.Output != ""
	if route.OSC != nil {
		mode, parameters = route.OSC.Mode, len(route.OSC.Mappings)
		for _, mapping := range route.OSC.Mappings {
			programs = programs || mode == "carla" && mapping.Program
		}
	}

	return fmt.Sprintf("no VST state; programs=%t CC=%d OSC=%s parameters=%d audio=%t JACK=%t",
		programs,
		len(route.Controls),
		mode,
		parameters,
		route.Audio != nil,
		route.JACK != nil)
}
