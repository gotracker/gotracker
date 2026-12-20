package play

import (
	"context"
	"errors"
	"fmt"
	"time"

	progressBar "github.com/cheggaaa/pb"

	"github.com/gotracker/gotracker/internal/feature"
	"github.com/gotracker/gotracker/internal/logging"
	"github.com/gotracker/gotracker/internal/output"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/format"
	itFeature "github.com/gotracker/playback/format/it/feature"
	"github.com/gotracker/playback/mixing"
	playbackOutput "github.com/gotracker/playback/output"
	playbackFeature "github.com/gotracker/playback/player/feature"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/song"
	"github.com/gotracker/playback/tracing"
)

func Playlist(pl *playlist.Playlist, features []playbackFeature.Feature, settings *Settings, outCfg *deviceCommon.Settings, debugCfg *DebugSettings, logger logging.Log) (bool, error) {
	var (
		progress  *progressBar.ProgressBar
		lastOrder int
		lastSong  int
	)

	finishProgress := func() {
		if progress != nil {
			progress.Set64(progress.Total)
			progress.Finish()
			progress = nil
		}
	}
	outCfg.OnRowOutput = func(kind deviceCommon.Kind, row deviceCommon.Row) {
		switch kind {
		case deviceCommon.KindSoundCard:
			if row.RowText != nil {
				logger.Printf("[%0.3d:%0.3d] %s\n", row.Order, row.Row, row.RowText.String())
			}
		case deviceCommon.KindFile:
			if progress == nil || lastSong != row.Song {
				finishProgress()
				progress = progressBar.StartNew(row.Orders)
				lastSong = row.Song
				lastOrder = row.Order
			}
			if lastOrder != row.Order {
				progress.Increment()
				lastOrder = row.Order
			}
		}
	}

	waveOut, deviceFeatures, err := output.CreateOutputDevice(*outCfg)
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	r := newRenderer(ctx, settings.NumPremixBuffers)
	deviceDone := make(chan error, 1)
	go func() {
		err := waveOut.Play(r.outBufs)
		cancel(err)
		deviceDone <- err
	}()

	features = append(deviceFeatures, features...)
	features = append(features, playbackFeature.IgnoreUnknownEffect{Enabled: !debugCfg.PanicOnUnhandledEffect})

	if debugCfg.Tracing {
		features = append(features, feature.EnableTracing{
			Filename: debugCfg.TracingFile,
		})
	}

	logger.Printf("Output device: %s\n", waveOut.Name())

	err = r.renderSongs(pl, features, settings, outCfg, func(m machine.MachineTicker, outCfg *deviceCommon.Settings, out *sampler.Sampler, tickInterval time.Duration, tracer tracing.Tracer) error {
		logger.Printf("Order Looping Enabled: %v\n", m.CanOrderLoop())
		logger.Printf("Song: %s\n", m.GetName())

		p, err := NewPlayer(ctx, tickInterval)
		if err != nil {
			return err
		}

		if err := p.Play(m, out, tracer); err != nil {
			return err
		}

		if err := p.WaitUntilDone(); err != nil {
			logger.Println()
			logger.Println(err)
			return err
		}

		return nil
	})
	close(r.outBufs)
	deviceErr := <-deviceDone
	closeErr := waveOut.Close()
	finishProgress()
	if deviceErr != nil && !errors.Is(deviceErr, song.ErrStopSong) && !errors.Is(deviceErr, context.Canceled) {
		return r.playedAtLeastOneEntry, errors.Join(deviceErr, closeErr)
	}
	if !r.playedAtLeastOneEntry || err != nil || closeErr != nil {
		return r.playedAtLeastOneEntry, errors.Join(err, closeErr)
	}

	logger.Println()
	logger.Println("done!")

	return true, nil
}

func getFeatureByType[T playbackFeature.Feature](features []playbackFeature.Feature) (T, bool) {
	var empty T
	if len(features) == 0 {
		return empty, false
	}

	for _, f := range features {
		switch v := f.(type) {
		case T:
			return v, true
		}
	}

	return empty, false
}

type renderer struct {
	playedAtLeastOneEntry bool
	ctx                   context.Context
	free                  <-chan *deviceCommon.Buffer
	outBufs               chan *deviceCommon.Buffer
	song, orders          int
}

func newRenderer(ctx context.Context, count int) *renderer {
	count = max(1, count)
	return &renderer{ctx: ctx, free: deviceCommon.NewBuffers(count), outBufs: make(chan *deviceCommon.Buffer, count)}
}

func (p *renderer) acquire() *deviceCommon.Buffer {
	select {
	case <-p.ctx.Done():
		return nil
	case buf := <-p.free:
		buf.Row.Song, buf.Row.Orders = p.song, p.orders
		return buf
	}
}

func (p *renderer) newSampler(cfg *deviceCommon.Settings, disableBlocks bool) *sampler.Sampler {
	out := sampler.NewSampler(cfg.SamplesPerSecond, cfg.Channels, float32(cfg.StereoSeparation)/100, nil)
	out.Mixer().DisableBlockVoices = disableBlocks
	if cfg.Channels == 2 {
		out.Stereo = &mixing.StereoMixer{DisableBlockVoices: disableBlocks}
		out.OnStereo = func(row render.RowRender, bus *mixing.StereoMixer) {
			if buf := p.acquire(); buf != nil {
				buf.Stereo(row, bus)
				p.outBufs <- buf
			}
		}
	} else {
		out.ReusePremix = true
		out.OnGenerate = func(data *playbackOutput.PremixData) {
			if buf := p.acquire(); buf != nil {
				buf.Premix(data)
				p.outBufs <- buf
			}
		}
	}
	return out
}

type playerCBFunc func(pb machine.MachineTicker, outCfg *deviceCommon.Settings, out *sampler.Sampler, tickInterval time.Duration, tracer tracing.Tracer) error

func (p *renderer) renderSongs(pl *playlist.Playlist, features []playbackFeature.Feature, renderSettings *Settings, outCfg *deviceCommon.Settings, startPlayingCB playerCBFunc) error {
	tickInterval := time.Duration(5) * time.Millisecond
	if setting, ok := getFeatureByType[feature.PlayerSleepInterval](features); ok {
		if setting.Enabled {
			tickInterval = setting.Interval
		} else {
			tickInterval = 0
		}
	}

	canPossiblyLoop := true
	if setting, ok := getFeatureByType[playbackFeature.SongLoop](features); ok {
		canPossiblyLoop = (setting.Count != 0)
	}

	out := p.newSampler(outCfg, renderSettings.DisableBlockVoices)

	var us settings.UserSettings

	for _, feat := range features {
		switch f := feat.(type) {
		case feature.EnableTracing:
			if err := us.SetupTracingWithFilename(f.Filename); err != nil {
				return err
			}
		}
	}

	defer us.CloseTracing()

	if count := renderSettings.renderWorkers(); count > 1 && us.Tracer == nil {
		const batchVoices = 96
		const maxTick = 100 * time.Millisecond
		frames := out.SampleRate / int(time.Second/maxTick)
		workers, err := mixing.NewVoiceWorkers(count, max(count, batchVoices), frames)
		if err != nil {
			return fmt.Errorf("could not create render workers: %w",
				err)
		}

		defer workers.Close()
		out.Workers = workers
	}

playlistLoop:
	for _, songIdx := range pl.GetPlaylist() {
		entry := pl.GetSong(songIdx)
		if entry == nil {
			continue
		}
		songData, songFmt, err := format.Load(entry.Filepath, features...)
		if err != nil {
			return fmt.Errorf("could not create song state: %w", err)
		}

		cfg := features

		cfg = append(cfg, playbackFeature.StartOrderAndRow{
			Order: entry.Start.Order,
			Row:   entry.Start.Row,
		})

		endOrder, endOrderSet := entry.End.Order.Get()
		endRow, endRowSet := entry.End.Row.Get()
		if endOrderSet && endRowSet && endOrder >= 0 && endRow >= 0 {
			cfg = append(cfg, playbackFeature.PlayUntilOrderAndRow{
				Order: endOrder,
				Row:   endRow,
			})
		}

		if tempo, ok := entry.Tempo.Get(); ok {
			cfg = append(cfg, playbackFeature.SetDefaultTempo{Tempo: tempo})
		}

		if bpm, ok := entry.BPM.Get(); ok {
			cfg = append(cfg, playbackFeature.SetDefaultBPM{BPM: bpm})
		}

		var loopCount int
		if canPossiblyLoop {
			if l, ok := entry.Loop.Count.Get(); ok {
				loopCount = l
			}
		}
		cfg = append(cfg,
			playbackFeature.SongLoop{Count: loopCount},
			itFeature.LongChannelOutput{Enabled: renderSettings.ITLongChannelOutput},
			itFeature.NewNoteActions{Enabled: renderSettings.ITEnableNNA})

		us.Reset()
		if songFmt != nil {
			if err := songFmt.ConvertFeaturesToSettings(&us, cfg); err != nil {
				return fmt.Errorf("could not configure playback settings: %w", err)
			}
		}

		us.CubicInterpolation = renderSettings.CubicInterpolation
		playback, err := machine.NewMachine(songData, us)
		if err != nil {
			return fmt.Errorf("could not create playback machine: %w", err)
		}

		p.song++
		p.orders = playback.GetNumOrders()
		if err = startPlayingCB(playback, outCfg, out, tickInterval, us.Tracer); err != nil {
			if p.ctx.Err() != nil {
				return context.Cause(p.ctx)
			}
			continue
		}

		pl.MarkPlayed(entry)

		p.playedAtLeastOneEntry = true
	}

	if pl.IsLooping() {
		goto playlistLoop
	}

	return nil
}
