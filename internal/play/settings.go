package play

import "runtime"

type Settings struct {
	Routes              string `pflag:"routes" env:"routes" usage:"YAML file containing approved route profiles"`
	Profile             string `pflag:"route-profile" env:"route_profile" usage:"name of the route profile to enable"`
	StrictRoutes        bool   `pflag:"strict-routes" env:"strict_routes" usage:"fail on unavailable routes"`
	RecordLive          bool   `pflag:"record-live" env:"-" usage:"enable live routes during real-time file recording"`
	NumPremixBuffers    int    `pflag:"num-buffers" env:"num_buffers" usage:"maximum number of outstanding output buffers"`
	RenderWorkers       int    `pflag:"render-workers" env:"render_workers" usage:"maximum render workers including the caller (0 = automatic, up to 4; 1 = inline)"`
	DisableBlockVoices  bool   `pflag:"disable-block-voices" env:"disable_block_voices" usage:"render voices one sample at a time instead of in blocks"`
	CubicInterpolation  bool   `pflag:"cubic-interpolation" env:"cubic_interpolation" usage:"use four-point cubic instead of linear PCM interpolation"`
	ITLongChannelOutput bool   `pflag:"it-long" env:"it_long" usage:"enable Impulse Tracker long channel display"`
	ITEnableNNA         bool   `pflag:"it-enable-nna" env:"it_enable_nna" usage:"enable Impulse Tracker New Note Actions"`
	ITAllSubsongs       bool   `pflag:"it-all-subsongs" env:"it_all_subsongs" usage:"play all IT subsongs consecutively without repeats"`
}

func DefaultRenderWorkers() int {
	return min(4, runtime.GOMAXPROCS(0))
}

func (s Settings) renderWorkers() int {
	if s.DisableBlockVoices {
		return 1
	}

	if s.RenderWorkers == 0 {
		return DefaultRenderWorkers()
	}

	maximum := max(DefaultRenderWorkers(), runtime.GOMAXPROCS(0)-2)
	return min(max(1, s.RenderWorkers), maximum)
}

type DebugSettings struct {
	PanicOnUnhandledEffect bool   `flag:"unhandled-effect-panic" env:"unhandled_effect_panic" usage:"panic when an unhandled effect is encountered"`
	Tracing                bool   `flag:"tracing" env:"tracing" usage:"enable tracing"`
	TracingFile            string `flag:"tracing-file" env:"tracing_file" usage:"tracing file to output to if tracing is enabled"`
}
