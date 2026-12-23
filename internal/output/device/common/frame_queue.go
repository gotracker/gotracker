package common

import (
	"sync"
	"sync/atomic"
)

type FrameQueue struct {
	mu          sync.Mutex
	played, end int64
	spans       []frameSpan
}

func (queue *FrameQueue) Append(counter *atomic.Int64, frames int) {
	if frames <= 0 {
		return
	}

	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.end += int64(frames)
	if last := len(queue.spans) - 1; last >= 0 && queue.spans[last].counter == counter {
		queue.spans[last].end = queue.end
		return
	}

	queue.spans = append(queue.spans, frameSpan{counter: counter, end: queue.end})
}

func (queue *FrameQueue) Advance(position int64) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.advance(min(position, queue.end))
}

func (queue *FrameQueue) advance(position int64) {
	for position > queue.played {
		span := queue.spans[0]
		played := min(position, span.end)
		if span.counter != nil {
			span.counter.Add(queue.played - played)
		}

		queue.played = played
		if played == span.end {
			last := len(queue.spans) - 1
			copy(queue.spans, queue.spans[1:])
			queue.spans[last] = frameSpan{}
			queue.spans = queue.spans[:last]
		}
	}
}

func (queue *FrameQueue) Reset() {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	queue.advance(queue.end)
	queue.played, queue.end = 0, 0
}
