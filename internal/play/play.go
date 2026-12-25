package play

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	progressBar "github.com/cheggaaa/pb"

	"github.com/gotracker/gotracker/internal/feature"
	"github.com/gotracker/gotracker/internal/host"
	"github.com/gotracker/gotracker/internal/logging"
	"github.com/gotracker/gotracker/internal/output"
	"github.com/gotracker/gotracker/internal/output/device"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/format"
	"github.com/gotracker/playback/format/it"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/volume"
	playbackOutput "github.com/gotracker/playback/output"
	playbackFeature "github.com/gotracker/playback/player/feature"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/plugin"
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

	var profile *host.Profile
	if settings.Routes != "" || settings.Profile != "" || settings.RecordLive || settings.StrictRoutes {
		profiles, err := host.ReadProfiles(settings.Routes)
		if err != nil {
			return false, err
		}

		selected, ok := profiles[settings.Profile]
		if !ok || settings.Profile == "" {
			return false, fmt.Errorf("missing route profile %q", settings.Profile)
		}

		selected.Strict = selected.Strict || settings.StrictRoutes
		profile = &selected
	}

	kind, deviceFeatures := output.DeviceFeatures(outCfg.Name)
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	r := newRenderer(ctx, settings.NumPremixBuffers)
	r.offline = kind == deviceCommon.KindFile && !settings.RecordLive
	if profile != nil {
		r.profile = profile
		r.report = func(message string) { logger.Println(message) }
	}

	var waveOut device.Device
	deviceDone := make(chan error, 1)
	startOutput := func() error {
		dev, err := device.CreateOutputDevice(*outCfg)
		if err != nil {
			return err
		}

		waveOut = dev
		logger.Printf("Output device: %s\n",
			dev.Name())
		go func() {
			err := dev.Play(r.outBufs)
			cancel(err)
			deviceDone <- err
		}()
		return nil
	}

	if kind != deviceCommon.KindFile {
		if err := startOutput(); err != nil {
			return false, err
		}
	}

	features = append(deviceFeatures, features...)
	features = append(features, playbackFeature.IgnoreUnknownEffect{Enabled: !debugCfg.PanicOnUnhandledEffect})

	if debugCfg.Tracing {
		features = append(features, feature.EnableTracing{
			Filename: debugCfg.TracingFile,
		})
	}

	err := r.renderSongs(pl, features, settings, outCfg, func(m machine.MachineTicker, outCfg *deviceCommon.Settings, out *sampler.Sampler, tickInterval time.Duration, tracer tracing.Tracer) error {
		if waveOut == nil {
			if err := startOutput(); err != nil {
				cancel(err)
				return err
			}
		}

		logger.Printf("Order Looping Enabled: %v\n",
			m.CanOrderLoop())
		logger.Printf("Song: %s\n",
			m.GetName())

		if r.session != nil && !r.offline {
			tickInterval = time.Millisecond
		}

		p, err := NewPlayer(ctx, tickInterval)
		if err != nil {
			return err
		}

		p.session = r.session
		p.fade = r.fade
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
	if waveOut == nil {
		return false, err
	}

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

type queueAwareWorkers interface {
	SetPlaybackQueue(func() int64)
}

type renderer struct {
	profile               *host.Profile
	session               *host.Session
	fade                  *entryFade
	offline               bool
	report                func(string)
	queued                atomic.Int64
	configure             func(*settings.UserSettings, song.Data) error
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

func (p *renderer) submit(buf *deviceCommon.Buffer) {
	if p.fade != nil {
		if p.fade.remaining > 0 {
			buf.Row.RowText = nil
			buf.FadeOut(p.fade.remaining, p.fade.ticks)
		} else if buf.SamplesLen > 0 {
			p.fade.started = true
		}
	}

	buf.Track(&p.queued)
	p.outBufs <- buf
}

func (p *renderer) newSampler(cfg *deviceCommon.Settings, disableBlocks bool, profile PlaybackProfile) *sampler.Sampler {
	out := sampler.NewSampler(cfg.SamplesPerSecond, cfg.Channels, float32(cfg.StereoSeparation)/100, nil)
	if p.offline {
		out.RenderPeriodFrames = out.SampleRate / 20
	}

	out.Mixer().DisableBlockVoices = disableBlocks
	if len(profile.Cards) > 1 || cfg.Channels > 4 || profile.Layout == "headphones" {
		out.Headphones, out.BassFeed = profile.Layout == "headphones", profile.BassFeed
		out.OnSpeakers = func(row render.RowRender, samples []volume.Volume) {
			if buf := p.acquire(); buf != nil {
				buf.Speakers(row, samples, cfg.Channels)
				p.submit(buf)
			}
		}
	} else if cfg.Channels == 2 {
		out.Stereo = &mixing.StereoMixer{DisableBlockVoices: disableBlocks}
		out.OnStereo = func(row render.RowRender, bus *mixing.StereoMixer) {
			if buf := p.acquire(); buf != nil {
				buf.Stereo(row, bus)
				p.submit(buf)
			}
		}
	} else {
		out.ReusePremix = true
		out.OnGenerate = func(data *playbackOutput.PremixData) {
			if buf := p.acquire(); buf != nil {
				buf.Premix(data)
				p.submit(buf)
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

	canPossiblyLoop := !p.offline
	if setting, ok := getFeatureByType[playbackFeature.SongLoop](features); ok {
		canPossiblyLoop = canPossiblyLoop && setting.Count != 0
	}

	out := p.newSampler(outCfg, renderSettings.DisableBlockVoices, renderSettings.Playback)
	if slides := renderSettings.Playback.LinearSlides; slides.IsSet() {
		features = append([]playbackFeature.Feature{playbackFeature.QuirksMode{LinearSlides: slides}}, features...)
	}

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

	if count := renderSettings.renderWorkers(); count > 1 && us.Tracer == nil && out.OnSpeakers == nil {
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

		loopCount, _ := entry.Loop.Count.Get()
		if !canPossiblyLoop {
			loopCount = 0
		}

		cfg = append(cfg, playbackFeature.SongLoop{Count: loopCount})

		renderSettings.Playback.resetPlayback(&us)
		us.SkipRowText = p.offline
		if songFmt == it.IT {
			us.LongChannelOutput = false
		}

		if songFmt != nil {
			if err := songFmt.ConvertFeaturesToSettings(&us, cfg); err != nil {
				return fmt.Errorf("could not configure playback settings: %w",
					err)
			}
		}

		renderSettings.Playback.apply(&us)
		if songFmt == it.IT {
			renderSettings.Playback.applyIT(&us)
		}

		us.Transport.QueuedFrames = p.queued.Load
		if p.configure != nil {
			if err := p.configure(&us, songData); err != nil {
				return err
			}
		}

		if p.profile != nil {
			p.session = &host.Session{
				Profile: *p.profile,
				Offline: p.offline,
				Report:  p.report,
				Rate:    out.SampleRate,
			}

			applyOverride(&p.session.Profile.LegacyPPQ, renderSettings.Playback.LegacyPPQ)
			if err := p.session.Configure(&us); err != nil {
				return errors.Join(err, p.session.Close())
			}
		}

		if out.Workers != nil && !p.offline {
			if live, ok := any(out.Workers).(queueAwareWorkers); ok {
				live.SetPlaybackQueue(us.Transport.QueuedFrames)
			}
		}

		p.fade = nil
		if ticks, ok := entry.Fadeout.Length.Get(); ok && ticks > 0 {
			p.fade = &entryFade{ticks: ticks, observer: us.Transport.Observer}
			if p.fade.observer != nil {
				us.Transport.Observer = p.fade
				if p.session != nil {
					p.session.RouteClock = &p.fade.position
				}
			}
		}

		playback, err := machine.NewMachine(songData, us)
		if err != nil {
			if p.session != nil {
				err = errors.Join(err, p.session.Close())
			}

			return fmt.Errorf("could not create playback machine: %w",
				err)
		}

		p.song++
		p.orders = playback.GetNumOrders()
		err = startPlayingCB(playback, outCfg, out, tickInterval, us.Tracer)
		if err == nil && p.ctx.Err() == nil {
			notify(playback, plugin.End)
		} else {
			notify(playback, plugin.Stop)
		}

		var closeErr error
		if closer, ok := playback.(interface{ Close() error }); ok {
			closeErr = closer.Close()
		}

		if p.session != nil {
			closeErr = errors.Join(closeErr, p.session.Close())
			p.session = nil
		}

		if closeErr != nil {
			return errors.Join(err, closeErr)
		}

		if err != nil && p.profile != nil && p.profile.Strict {
			return err
		}

		if err != nil || p.ctx.Err() != nil {
			if p.ctx.Err() != nil {
				return context.Cause(p.ctx)
			}

			continue
		}

		pl.MarkPlayed(entry)

		p.playedAtLeastOneEntry = true
	}

	if canPossiblyLoop && pl.IsLooping() {
		goto playlistLoop
	}

	return nil
}
