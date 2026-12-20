package play

type Settings struct {
	NumPremixBuffers    int  `pflag:"num-buffers" env:"num_buffers" usage:"maximum number of outstanding output buffers"`
	DisableBlockVoices  bool `pflag:"disable-block-voices" env:"disable_block_voices" usage:"render voices one sample at a time instead of in blocks"`
	CubicInterpolation  bool `pflag:"cubic-interpolation" env:"cubic_interpolation" usage:"use four-point cubic instead of linear PCM interpolation"`
	ITLongChannelOutput bool `pflag:"it-long" env:"it_long" usage:"enable Impulse Tracker long channel display"`
	ITEnableNNA         bool `pflag:"it-enable-nna" env:"it_enable_nna" usage:"enable Impulse Tracker New Note Actions"`
}

type DebugSettings struct {
	PanicOnUnhandledEffect bool   `flag:"unhandled-effect-panic" env:"unhandled_effect_panic" usage:"panic when an unhandled effect is encountered"`
	Tracing                bool   `flag:"tracing" env:"tracing" usage:"enable tracing"`
	TracingFile            string `flag:"tracing-file" env:"tracing_file" usage:"tracing file to output to if tracing is enabled"`
}
