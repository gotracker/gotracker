package main_test

import (
	"errors"
	"testing"

	"github.com/gotracker/playback/format"
	"github.com/gotracker/playback/player/feature"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/song"
)

func BenchmarkPlayerS3M(b *testing.B) {
	var sd song.Data
	var sfmt format.Format
	var err error
	b.Run("load_s3m", func(b *testing.B) {
		sd, sfmt, err = format.Load("test/celestial_fantasia.s3m")
		if err != nil {
			b.Error(err)
		}
	})

	var us settings.UserSettings
	us.Reset()

	if err := sfmt.ConvertFeaturesToSettings(&us, []feature.Feature{feature.SongLoop{Count: 0}}); err != nil {
		b.Error(err)
	}

	pb, err := machine.NewMachine(sd, us)
	if err != nil {
		b.Error(err)
	}

	out := sampler.NewSampler(44100, 2, 0.5, nil)

	for err == nil {
		b.Run("generate_s3m", func(b *testing.B) {
			b.Helper()
			b.ReportAllocs()
			if err := pb.Advance(); err != nil {
				if !errors.Is(err, song.ErrStopSong) {
					b.Error(err)
				}
				return
			}
			if err := pb.Render(out); err != nil {
				if !errors.Is(err, song.ErrStopSong) {
					b.Error(err)
				}
				return
			}
		})
	}
}

func BenchmarkIT(b *testing.B) {
	const fixture = "test/fq-hypno.it"

	b.Run("load_it", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, _, err := format.Load(fixture); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("generate_it", func(b *testing.B) {
		sd, sfmt, err := format.Load(fixture)
		if err != nil {
			b.Fatal(err)
		}

		var us settings.UserSettings
		us.Reset()
		if err := sfmt.ConvertFeaturesToSettings(&us, []feature.Feature{feature.SongLoop{Count: -1}}); err != nil {
			b.Fatal(err)
		}

		pb, err := machine.NewMachine(sd, us)
		if err != nil {
			b.Fatal(err)
		}

		out := sampler.NewSampler(44100, 2, 0.5, nil)
		b.ReportAllocs()
		for b.Loop() {
			if err := pb.Tick(out); err != nil {
				b.Fatal(err)
			}
		}
	})
}
