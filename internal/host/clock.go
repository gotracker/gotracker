package host

import (
	"math"
	"time"

	"github.com/gotracker/playback/plugin"
)

type clockLeader struct {
	interval float64
	running  bool
	next     float64
	bar      float64
}

func short(status, first, second byte) plugin.MIDIEvent {
	return plugin.MIDIEvent{Short: [3]byte{status, first, second}}
}

func (leader *clockLeader) events(position plugin.Transport, enabled bool, send func(plugin.MIDIEvent)) {
	if !enabled {
		return
	}

	if !position.Playing || position.Draining {
		if leader.running {
			send(short(0xfc, 0, 0))
		}

		leader.running = false
		return
	}

	if position.Rate <= 0 || position.Tempo <= 0 || position.Tempo > 100000 || math.IsNaN(position.Tempo) {
		return
	}

	pointer := func() {
		if position.PPQ >= 0 && position.PPQ < 4096 {
			value := int(position.PPQ * 4)
			send(short(0xf2, byte(value&127), byte(value>>7)))
		}
	}

	switch position.Transition {
	case plugin.Seek:
		if leader.running {
			send(short(0xfc, 0, 0))
		}

		pointer()
		send(short(0xfb, 0, 0))
		leader.next = 0
	case plugin.Start:
		send(short(0xfa, 0, 0))
		pointer()
		leader.next = 0
	case plugin.Resume:
		send(short(0xfb, 0, 0))
		leader.next = 0
	default:
		if position.Bar != leader.bar {
			pointer()
		}
	}

	leader.running, leader.bar = true, position.Bar
	interval := 2.5 * float64(position.Rate) / position.Tempo
	if leader.interval > 0 && leader.interval != interval {
		leader.next *= interval / leader.interval
	}

	leader.interval = interval
	for int(math.Round(leader.next)) < position.Frames {
		event := short(0xf8, 0, 0)
		event.Offset = max(0, int(math.Round(leader.next)))
		send(event)
		leader.next += interval
	}

	leader.next -= float64(position.Frames)
}

type follower struct {
	phase                        time.Duration
	longIntervals                int
	freeRun, playing, lost, seek bool
	last                         time.Time
	interval                     time.Duration
	beat                         float64
}

func (clock *follower) receive(message [3]byte, now time.Time) {
	switch message[0] {
	case 0xf2:
		clock.beat = float64(int(message[1]&127)+int(message[2]&127)*128) / 4
		clock.seek = true
	case 0xfa, 0xfb:
		if message[0] == 0xfa {
			clock.beat, clock.seek = 0, true
		}

		clock.playing, clock.lost, clock.last = true, false, now
		clock.phase, clock.longIntervals = 0, 0
	case 0xfc:
		clock.playing, clock.lost = false, false
	case 0xf8:
		delta := now.Sub(clock.last)
		clock.last = now
		if clock.lost {
			clock.lost = false
			if clock.playing && clock.freeRun && clock.interval > 0 {
				clock.phase = delta % clock.interval
				if clock.phase > clock.interval/2 {
					clock.phase -= clock.interval
				}
			}

			return
		}

		if delta < 2500*time.Microsecond || delta > 500*time.Millisecond {
			return
		}

		if clock.interval == 0 {
			clock.interval = delta
			return
		}

		if delta > clock.interval*3/2 {
			clock.longIntervals++
			pulses := (delta + clock.interval/2) / clock.interval
			if clock.longIntervals < 3 && pulses <= 4 && absDuration(delta-pulses*clock.interval) < clock.interval/5 {
				delta /= pulses
			}
		} else {
			clock.longIntervals = 0
		}

		clock.interval += (delta - clock.interval) / 8
	}
}

func absDuration(value time.Duration) time.Duration { return max(value, -value) }

func (clock *follower) poll(now time.Time) (bool, float64) {
	if clock.playing && now.Sub(clock.last) > max(500*time.Millisecond, clock.interval*6) {
		clock.lost = true
		clock.playing = clock.freeRun && clock.interval > 0
	}

	if clock.interval <= 0 {
		return false, 0
	}

	interval := clock.interval
	if clock.playing && clock.phase != 0 {
		correction := min(interval/50, max(-interval/50, clock.phase))
		interval += correction
	}

	return clock.playing, float64(2500*time.Millisecond) / float64(interval)
}
