package bench

import (
	"math"
	"math/bits"
	"time"
)

// Latency summarizes nanosecond latency samples collected during a benchmark.
// Quantiles are nearest-rank bucket upper bounds clamped to the observed
// maximum; bucket width is at most 1.6% plus 1ns.
type Latency struct {
	// Count is the number of recorded samples.
	Count uint64 `json:"count"`

	// MinNS and MaxNS bound the observed durations in nanoseconds.
	MinNS int64 `json:"min_ns"`
	MaxNS int64 `json:"max_ns"`

	// MeanNS is the arithmetic mean in nanoseconds.
	MeanNS float64 `json:"mean_ns"`

	// P50NS, P95NS and P99NS are nearest-rank quantile upper bounds.
	P50NS int64 `json:"p50_ns"`
	P95NS int64 `json:"p95_ns"`
	P99NS int64 `json:"p99_ns"`
}

// histogram is a bounded log-linear latency histogram with zero-allocation
// recording. Small values are exact; each following power-of-two range uses 64
// buckets. Each worker owns two roughly 30 KiB histograms regardless of
// operation count.
type histogram struct {
	buckets [128 + 56*64]uint64
	count   uint64
	min     int64
	max     int64

	// sumLo and sumHi form a 128-bit sum to avoid overflow on long runs.
	sumLo uint64
	sumHi uint64
}

// record adds one duration to the histogram without allocating.
func (h *histogram) record(d time.Duration) {
	d = max(d, 0)
	nanoseconds := uint64(d)

	index := 0
	if nanoseconds < 128 {
		index = int(nanoseconds)
	} else {
		shift := bits.Len64(nanoseconds) - 7
		index = 128 + (shift-1)*64 + int((nanoseconds>>shift)&63)
	}

	h.buckets[index]++
	if h.count == 0 || int64(d) < h.min {
		h.min = int64(d)
	}
	if int64(d) > h.max {
		h.max = int64(d)
	}
	h.count++

	var carry uint64
	h.sumLo, carry = bits.Add64(h.sumLo, nanoseconds, 0)
	h.sumHi, _ = bits.Add64(h.sumHi, 0, carry)
}

// merge folds another histogram into this one. Empty histograms are ignored.
func (h *histogram) merge(other *histogram) {
	if other.count == 0 {
		return
	}

	for index, count := range other.buckets {
		h.buckets[index] += count
	}
	if h.count == 0 || other.min < h.min {
		h.min = other.min
	}
	h.max = max(h.max, other.max)
	h.count += other.count

	var carry uint64
	h.sumLo, carry = bits.Add64(h.sumLo, other.sumLo, 0)
	h.sumHi, _ = bits.Add64(h.sumHi, other.sumHi, carry)
}

// quantile returns the bucket upper bound for a nearest-rank percentile.
func (h *histogram) quantile(percent uint64) int64 {
	// ceil(count * percent / 100) without overflowing count * percent.
	rank := h.count/100*percent + (h.count%100*percent+99)/100

	var seen uint64
	for index, count := range h.buckets {
		seen += count
		if seen < rank {
			continue
		}

		upper := int64(index)
		if index >= 128 {
			shift := uint((index-128)/64 + 1)
			mantissa := uint64((index-128)%64 + 64)
			value := ((mantissa + 1) << shift) - 1
			upper = int64(min(value, uint64(math.MaxInt64)))
		}
		return min(upper, h.max)
	}
	return h.max
}

// summary returns nil for an empty histogram, otherwise the aggregated latency
// statistics in nanoseconds.
func (h *histogram) summary() *Latency {
	if h.count == 0 {
		return nil
	}

	mean := (math.Ldexp(float64(h.sumHi), 64) + float64(h.sumLo)) / float64(h.count)
	return &Latency{
		Count:  h.count,
		MinNS:  h.min,
		MeanNS: mean,
		P50NS:  h.quantile(50),
		P95NS:  h.quantile(95),
		P99NS:  h.quantile(99),
		MaxNS:  h.max,
	}
}
