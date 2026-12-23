package common

import "sync/atomic"

type frameSpan struct {
	counter *atomic.Int64
	end     int64
}
