package play

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/gotracker/gotracker/internal/host"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/plugin"
	"github.com/gotracker/playback/song"
	"github.com/gotracker/playback/tracing"
)

type playerState int

const (
	playerStateIdle = playerState(iota)
	playerStatePlaying
	playerStatePaused
	playerStateStopped
)

type playerOperation int

const (
	playerOperationPlay = playerOperation(iota)
	playerOperationResume
	playerOperationPause
	playerOperationStop
	playerOperationSeek
)

type playerOp struct {
	beat     float64
	op       playerOperation
	response func(err error)
}

type entryFade struct {
	ticks, remaining int
	started          bool
}

// Player is a player of fine tracked musics
type Player struct {
	draining       bool
	drained        int
	fade           *entryFade
	session        *host.Session
	ctx            context.Context
	cancel         context.CancelCauseFunc
	state          playerState
	opCh           chan playerOp
	done           chan struct{}
	lastUpdateTime time.Time
	m              machine.MachineTicker
	s              *sampler.Sampler
	tracer         tracing.Tracer
	ticker         *time.Ticker
	tickerCh       <-chan time.Time
	myTickerCh     chan time.Time
}

// NewPlayer returns a new Player instance
func NewPlayer(ctx context.Context, tickInterval time.Duration) (*Player, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	myCtx, cancel := context.WithCancelCause(ctx)

	p := Player{
		ctx:    myCtx,
		cancel: cancel,
		state:  playerStateIdle,
		opCh:   make(chan playerOp, 1),
		done:   make(chan struct{}),
	}

	if tickInterval != time.Duration(0) {
		p.ticker = time.NewTicker(tickInterval)
		p.tickerCh = p.ticker.C
	} else {
		p.myTickerCh = make(chan time.Time, 1)
		p.tickerCh = p.myTickerCh
		p.myTickerCh <- time.Now()
	}

	go func() {
		defer func() {
			close(p.done)

			if p.ticker != nil {
				p.ticker.Stop()
			} else {
				close(p.myTickerCh)
			}
		}()
		err := p.runStateMachine()
		if err == nil {
			err = song.ErrStopSong
		}

		p.state = playerStateStopped
		p.cancel(err)
	}()

	return &p, nil
}

// Play starts a player playing
func (p *Player) Play(m machine.MachineTicker, out *sampler.Sampler, tracer tracing.Tracer) error {
	if err := p.ctx.Err(); err != nil {
		return err
	}

	p.m = m
	p.s = out
	p.tracer = tracer
	return p.enqueueAndAwaitResponse(playerOperationPlay)
}

func notify(player machine.MachineTicker, change plugin.Transition) {
	if host, ok := player.(machine.TransportControl); ok {
		host.NotifyTransport(change)
	}
}

func (p *Player) Pause() error  { return p.enqueueAndAwaitResponse(playerOperationPause) }
func (p *Player) Resume() error { return p.enqueueAndAwaitResponse(playerOperationResume) }
func (p *Player) Stop() error   { return p.enqueueAndAwaitResponse(playerOperationStop) }

func (p *Player) SeekBeat(beat float64) error {
	return p.submit(playerOp{op: playerOperationSeek, beat: beat})
}

func (p *Player) seek(beat float64) error {
	if host, ok := p.m.(machine.TransportControl); ok {
		if err := host.SeekBeat(beat); err != nil {
			return err
		}

		p.draining, p.drained = false, 0
		if p.fade != nil {
			p.fade.remaining, p.fade.started = 0, false
		}

		return nil
	}

	return errors.New("player does not support seeking")
}

func (p *Player) enqueueAndAwaitResponse(op playerOperation) error {
	return p.submit(playerOp{op: op})
}

func (p *Player) submit(op playerOp) error {
	result := make(chan error, 1)
	op.response = func(err error) { result <- err }
	select {
	case p.opCh <- op:
	case <-p.done:
		return p.WaitUntilDone()
	}

	select {
	case err := <-result:
		return err
	case <-p.done:
		return p.WaitUntilDone()
	}
}

// WaitUntilDone waits until the player is done
func (p *Player) WaitUntilDone() error {
	<-p.done
	if err := p.ctx.Err(); err != nil {
		switch {
		case errors.Is(err, song.ErrStopSong):
			return nil
		case errors.Is(err, context.Canceled):
			err := context.Cause(p.ctx)
			if errors.Is(err, song.ErrStopSong) {
				return nil
			}
			return err
		default:
			return err
		}
	}
	return nil
}

func (p *Player) runStateMachine() error {
	for {
		var stateFunc func() error
		switch p.state {
		case playerStateIdle:
			stateFunc = p.runStateIdle
		case playerStatePlaying:
			stateFunc = p.runStatePlaying
		case playerStatePaused:
			stateFunc = p.runStatePaused
		default:
			return song.ErrStopSong
		}
		if err := stateFunc(); err != nil {
			return err
		}
	}
}

func (p *Player) runStateIdle() error {
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case op := <-p.opCh:
		switch op.op {
		case playerOperationPlay:
			p.lastUpdateTime = time.Now()
			p.state = playerStatePlaying
			op.response(nil)
		case playerOperationPause:
			// eat it if we're idle.
			op.response(nil)
		case playerOperationResume:
			op.response(nil)
		case playerOperationStop:
			op.response(nil)
			return song.ErrStopSong
		default:
			op.response(fmt.Errorf("unhandled player operation while idle: %d", op.op))
			return song.ErrStopSong
		}
	}
	return nil
}

func (p *Player) runStatePaused() error {
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case op := <-p.opCh:
		switch op.op {
		case playerOperationPlay:
			op.response(errors.New("already playing"))
		case playerOperationPause:
			// eat it if we're already paused.
			op.response(nil)
		case playerOperationResume:
			notify(p.m, plugin.Resume)
			op.response(nil)
			p.lastUpdateTime = time.Now()
			p.state = playerStatePlaying
		case playerOperationSeek:
			op.response(p.seek(op.beat))
		case playerOperationStop:
			notify(p.m, plugin.Stop)
			op.response(nil)
			return song.ErrStopSong
		default:
			op.response(fmt.Errorf("unhandled player operation while paused: %d", op.op))
			return song.ErrStopSong
		}
	}
	return nil
}

func (p *Player) runStatePlaying() error {
	select {
	case <-p.ctx.Done():
		return p.ctx.Err()
	case op := <-p.opCh:
		switch op.op {
		case playerOperationPlay:
			op.response(errors.New("already playing"))
		case playerOperationPause:
			notify(p.m, plugin.Pause)
			op.response(nil)
			p.state = playerStatePaused
			return nil
		case playerOperationSeek:
			op.response(p.seek(op.beat))
			return nil
		case playerOperationResume:
			// eat it if we're already playing.
			op.response(nil)
		case playerOperationStop:
			notify(p.m, plugin.Stop)
			op.response(nil)
			return song.ErrStopSong
		default:
			op.response(fmt.Errorf("unhandled player operation while playing: %d", op.op))
			return song.ErrStopSong
		}

	case <-p.tickerCh:
		if p.ticker == nil {
			// give ourselves something to hit the next time through
			p.myTickerCh <- time.Now()
		}
	}

	// run our update
	now := time.Now()
	delta := now.Sub(p.lastUpdateTime)
	err := p.update(delta)
	p.lastUpdateTime = now
	return err
}

func (p *Player) update(delta time.Duration) error {
	remaining := delta

	var first time.Duration
	firstSet := false

	for !firstSet || remaining < first {
		if p.session != nil && !p.session.Offline {
			if firstSet {
				return nil
			}

			control := p.m.(machine.TransportControl)
			if p.draining {
				control = playerTransport{TransportControl: control, player: p}
			}

			ready, err := p.session.Ready(control, time.Now())
			if err != nil || !ready {
				return err
			}
		}

		if err := p.ctx.Err(); err != nil {
			return err
		}

		if err := func() error {
			defer func() {
				if p.tracer != nil {
					p.tracer.OutputTraces()
				}
			}()

			start := time.Now()
			if !p.draining {
				if err := p.m.Advance(); err != nil {
					if !errors.Is(err, song.ErrStopSong) || p.s == nil {
						return err
					}

					if p.fade != nil {
						if !p.fade.started {
							return err
						}

						p.fade.remaining = p.fade.ticks
					} else if p.session == nil || p.s.OnSpeakers == nil && (p.s.Stereo == nil || p.s.OnStereo == nil) {
						return err
					}

					p.draining = true
				}
			}

			if p.draining && p.fade != nil {
				if p.fade.remaining == 0 {
					return song.ErrStopSong
				}

				if err := p.m.Render(p.s); err != nil {
					return err
				}

				p.fade.remaining--
			} else if p.draining && p.drained >= 60*p.s.SampleRate {
				return song.ErrStopSong
			} else if p.draining && p.s.OnSpeakers != nil {
				drainer, ok := p.m.(interface {
					DrainSpeakers(*sampler.Sampler) (int, error)
				})
				if !ok {
					return song.ErrStopSong
				}

				frames, err := drainer.DrainSpeakers(p.s)
				if err != nil {
					return err
				}

				if frames == 0 {
					return song.ErrStopSong
				}

				p.drained += frames
			} else if p.draining {
				if !p.s.Stereo.Drain() {
					return song.ErrStopSong
				}

				p.drained += len(p.s.Stereo.Frames)
				p.s.OnStereo(render.RowRender{}, p.s.Stereo)
			} else if p.s != nil {
				if err := p.m.Render(p.s); err != nil {
					return err
				}
			}
			dur := time.Since(start)

			if !firstSet {
				firstSet = true
				first = dur
			}

			remaining -= dur
			return nil
		}(); err != nil {
			return err
		}
	}

	return nil
}
