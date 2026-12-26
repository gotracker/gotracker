package host

import (
	"bytes"
	"cmp"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gotracker/playback/plugin"
)

type scheduled struct {
	when  time.Time
	event plugin.MIDIEvent
}

type delivery struct {
	batch      []scheduled
	generation uint64
	finish     bool
}

type endpoint struct {
	position                       plugin.Transport
	latency                        float64
	channel                        byte
	timing                         bool
	leader                         clockLeader
	input                          io.Closer
	output                         Output
	incoming                       chan scheduled
	overflow                       chan struct{}
	jobs                           chan delivery
	generation                     atomic.Uint64
	dumpBudget                     atomic.Int64
	lastDue                        time.Time
	abort                          chan struct{}
	abortOnce                      sync.Once
	done                           chan struct{}
	closeOnce                      sync.Once
	closeErr, writeErr, errorState error
	end                            bool
	now                            func() time.Time
}

func newEndpoint(output Output) *endpoint {
	port := &endpoint{output: output, incoming: make(chan scheduled, 1024), overflow: make(chan struct{}, 1), now: time.Now}
	if output != nil {
		port.jobs = make(chan delivery, 256)
		port.abort = make(chan struct{})
		port.done = make(chan struct{})
		go port.run()
	}

	return port
}

func (port *endpoint) receive(event plugin.MIDIEvent, when time.Time) {
	event.SysEx = bytes.Clone(event.SysEx)
	select {
	case port.incoming <- scheduled{when, event}:
	default:
		select {
		case port.overflow <- struct{}{}:
		default:
		}
	}
}

func dumpBudget(batch []scheduled) int64 {
	var budget time.Duration
	for _, item := range batch {
		budget += sysExTimeout(item.event.SysEx)
	}

	return int64(budget)
}

func (port *endpoint) run() {
	defer close(port.done)
	deliver := func(item scheduled) error {
		return writeMIDI(port.output, item.event, port.abort)
	}

	if timed, ok := port.output.(interface{ writeScheduled(scheduled) error }); ok {
		deliver = timed.writeScheduled
	}

	var state notes
	var running bool
	cleanup := func() error {
		if output, ok := port.output.(interface{ handlesCleanup() bool }); ok && output.handlesCleanup() {
			return nil
		}

		var err error
		if running {
			err = port.output.Write(short(0xfc, 0, 0))
			running = false
		}

		return errors.Join(err, state.release(port.output.Write))
	}

	defer func() {
		port.writeErr = errors.Join(port.writeErr, cleanup(), port.output.Close())
	}()
	var pending []scheduled
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	finishing := false
	var generation uint64
	for {
		var ready <-chan time.Time
		if len(pending) > 0 {
			timer.Reset(max(0, pending[0].when.Sub(port.now())))
			ready = timer.C
		} else if finishing {
			return
		}

		select {
		case <-port.abort:
			return
		case job := <-port.jobs:
			if job.generation != port.generation.Load() {
				port.dumpBudget.Add(-dumpBudget(job.batch))
				continue
			}

			if job.generation != generation {
				generation = job.generation
				port.dumpBudget.Add(-dumpBudget(pending))
				clear(pending)
				pending = pending[:0]
				if port.writeErr = cleanup(); port.writeErr != nil {
					return
				}
			}

			finishing = job.finish
			if len(pending)+len(job.batch) > 16384 {
				port.writeErr = errors.New("MIDI scheduled queue full")
				return
			}

			reorder := len(pending) > 0 && len(job.batch) > 0 && pending[len(pending)-1].when.After(job.batch[0].when)
			pending = append(pending, job.batch...)
			if reorder {
				slices.SortStableFunc(pending, func(left, right scheduled) int { return left.when.Compare(right.when) })
			}

		case <-ready:
			if port.generation.Load() != generation {
				continue
			}

			item := pending[0]
			pending[0] = scheduled{}
			pending = pending[1:]
			if err := deliver(item); err != nil {
				port.writeErr = err
				return
			}

			event := item.event
			if event.SysEx != nil {
				port.dumpBudget.Add(-int64(sysExTimeout(event.SysEx)))
			} else {
				state.record(event.Short)
				switch event.Short[0] {
				case 0xfa, 0xfb:
					running = true
				case 0xfc:
					running = false
				}
			}
		}
	}
}

func (port *endpoint) cancel() {
	if port.output != nil {
		port.abortOnce.Do(func() {
			port.generation.Add(1)
			close(port.abort)
		})
	}
}

func (port *endpoint) enqueue(job delivery) error {
	if port.output == nil {
		return nil
	}

	select {
	case <-port.done:
		return errors.Join(io.ErrClosedPipe, port.writeErr)
	default:
	}

	job.generation = port.generation.Load()
	budget := dumpBudget(job.batch)
	if budget != 0 {
		port.dumpBudget.Add(budget)
	}

	select {
	case port.jobs <- job:
		if count := len(job.batch); count > 0 && job.batch[count-1].when.After(port.lastDue) {
			port.lastDue = job.batch[count-1].when
		}

		return nil
	default:
		port.dumpBudget.Add(-budget)
		port.cancel()
		return errors.New("MIDI delivery queue full")
	}
}

func (port *endpoint) SetTransport(position plugin.Transport) {
	port.position = position
	if position.Transition == plugin.End {
		port.end = true
		return
	}

	if position.Transition == plugin.Pause || position.Transition == plugin.Stop || position.Transition == plugin.Seek {
		port.leader = clockLeader{}
		port.lastDue = time.Time{}
		port.generation.Add(1)
		port.errorState = port.enqueue(delivery{})
		for count := len(port.incoming); count > 0; count-- {
			<-port.incoming
		}
	}
}

func (port *endpoint) ProcessMIDI(events []plugin.MIDIEvent, frames, rate int, send func(plugin.MIDIEvent)) error {
	if port.errorState != nil {
		return port.errorState
	}

	if frames <= 0 || rate <= 0 {
		return nil
	}

	select {
	case <-port.overflow:
		port.cancel()
		return errors.New("MIDI input overflow")
	default:
	}

	start := port.now()
	if port.output != nil {
		var batch []scheduled
		push := func(event plugin.MIDIEvent) {
			if event.Offset < 0 || event.Offset >= frames {
				return
			}

			if port.channel != 0 && event.Short[0] >= 128 && event.Short[0] < 240 {
				event.Short[0] = event.Short[0]&240 | (port.channel - 1)
			}

			event.SysEx = bytes.Clone(event.SysEx)
			wait := port.position.DelayFrames(event.Offset, port.latency)
			batch = append(batch, scheduled{start.Add(time.Duration(wait) * time.Second / time.Duration(rate)), event})
		}

		port.leader.events(port.position, port.timing, push)
		for _, event := range events {
			push(event)
		}

		slices.SortStableFunc(batch, func(left, right scheduled) int { return cmp.Compare(left.event.Offset, right.event.Offset) })
		if len(batch) > 0 {
			if err := port.enqueue(delivery{batch: batch}); err != nil {
				return err
			}
		}
	}

	for count := len(port.incoming); count > 0; count-- {
		item := <-port.incoming
		item.event.Offset = min(frames-1, max(0, frames+int(item.when.Sub(start)*time.Duration(rate)/time.Second)))
		send(item.event)
	}

	return nil
}

func (port *endpoint) Close() error {
	port.closeOnce.Do(func() {
		if !port.end {
			port.cancel()
		}

		if port.input != nil {
			port.closeErr = port.input.Close()
		}

		if port.output == nil {
			return
		}

		const shutdownTimeout = 3 * time.Second
		timeout := shutdownTimeout
		output, tracksDrain := port.output.(interface{ drainProgress() uint64 })
		var progress uint64
		if tracksDrain {
			progress = output.drainProgress()
		}

		if port.end {
			timeout += max(0, port.lastDue.Sub(port.now()))
			timeout += time.Duration(port.dumpBudget.Load())
		}

		deadline := time.NewTimer(timeout)
		defer deadline.Stop()
		if port.end {
			select {
			case port.jobs <- delivery{generation: port.generation.Load(), finish: true}:
			case <-port.done:
			case <-deadline.C:
				port.cancel()
				port.closeErr = errors.Join(port.closeErr, errors.New("MIDI shutdown queue timed out"))
				deadline.Reset(shutdownTimeout)
			}
		}

		for {
			select {
			case <-port.done:
				port.closeErr = errors.Join(port.closeErr, port.writeErr)
				return
			case <-deadline.C:
			}

			if !tracksDrain || output.drainProgress() == progress {
				break
			}

			progress = output.drainProgress()
			deadline.Reset(shutdownTimeout)
		}

		port.cancel()
		port.closeErr = errors.Join(port.closeErr, errors.New("MIDI shutdown timed out"))
		if port.end {
			deadline.Reset(shutdownTimeout)
			select {
			case <-port.done:
				port.closeErr = errors.Join(port.closeErr, port.writeErr)
			case <-deadline.C:
			}
		}
	})
	return port.closeErr
}
