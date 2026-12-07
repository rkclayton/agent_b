package broker

import (
	"sync"
	"sync/atomic"
	"time"
)

// A nonfatal ERROR rate_limited is the broker's relay refusing one frame by its standing,
// before the frame's counter is spent; the connection stays (agent_b_server
// internal/broker/server.go, relay refused). Both roles send the same bytes again, first
// after rateRetryFirst, doubling to rateRetryMax while the answer repeats, and give up on
// those frames when rateGiveUpAfter has passed since the first refusal: each is then one
// clear failure, and the connection stays (item 34z).
var rateRetryFirst, rateRetryMax, rateGiveUpAfter atomic.Int64

func init() {
	rateRetryFirst.Store(int64(time.Second))
	rateRetryMax.Store(int64(30 * time.Second))
	rateGiveUpAfter.Store(int64(2 * time.Minute))
}

// rateRetryDelay is the wait before the tries-th resend (0 for the first).
func rateRetryDelay(tries int) time.Duration {
	delay, ceiling := time.Duration(rateRetryFirst.Load()), time.Duration(rateRetryMax.Load())
	for range min(tries, 32) {
		delay *= 2
		if delay >= ceiling {
			return ceiling
		}
	}
	return min(delay, ceiling)
}

// rateLimitDetails are the broker's relay standings; any other detail counts as other.
var rateLimitDetails = map[string]bool{"blocked": true, "over_allowance": true}

func rateLimitWord(detail string) string {
	if rateLimitDetails[detail] {
		return detail
	}
	return "other"
}

// rateCounts counts nonfatal rate_limited answers by detail word, at most three keys.
type rateCounts struct {
	mu     sync.Mutex
	counts map[string]int64
}

func (r *rateCounts) add(detail string) string {
	word := rateLimitWord(detail)
	r.mu.Lock()
	if r.counts == nil {
		r.counts = map[string]int64{}
	}
	if r.counts[word] < 1<<40 {
		r.counts[word]++
	}
	r.mu.Unlock()
	return word
}

func (r *rateCounts) snapshot() map[string]int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]int64, len(r.counts))
	for word, count := range r.counts {
		out[word] = count
	}
	return out
}
