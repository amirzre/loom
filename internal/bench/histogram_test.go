package bench

import (
	"math"
	"testing"
	"time"
)

func TestHistogramSummaryAndMerge(t *testing.T) {
	var first, second histogram
	if first.summary() != nil {
		t.Fatal("empty distribution fabricated latency")
	}

	for _, duration := range []time.Duration{10, 20, 30, 40} {
		first.record(duration)
	}
	second.record(50)
	first.merge(&second)

	summary := first.summary()
	if summary.Count != 5 ||
		summary.MinNS != 10 ||
		summary.MaxNS != 50 ||
		summary.MeanNS != 30 ||
		summary.P50NS != 30 ||
		summary.P95NS != 50 ||
		summary.P99NS != 50 {
		t.Fatalf("wrong summary: %+v", summary)
	}
}

func TestHistogramQuantileUpperBounds(t *testing.T) {
	for n := int64(1); n < math.MaxInt64/2; n = n*2 + 17 {
		for _, value := range []int64{n, n + 1, n + n/2} {
			var histogramValue histogram
			histogramValue.record(time.Duration(value))
			histogramValue.record(time.Duration(value + value/2))
			summary := histogramValue.summary()
			if summary.P50NS < value || float64(summary.P50NS-value) > float64(value)*0.016+1 {
				t.Fatalf("bucket error at %d: %+v", value, summary)
			}
		}
	}

	var large histogram
	large.record(time.Duration(math.MaxInt64))
	large.record(time.Duration(math.MaxInt64))
	if large.summary().MeanNS < float64(math.MaxInt64)-1024 {
		t.Fatal("sum overflowed")
	}
}

func TestHistogramRecordingDoesNotAllocate(t *testing.T) {
	var h histogram
	if allocations := testing.AllocsPerRun(1000, func() {
		h.record(123456 * time.Nanosecond)
	}); allocations != 0 {
		t.Fatalf("record allocated %f", allocations)
	}
}

func BenchmarkHistogramRecord(b *testing.B) {
	var h histogram
	b.ReportAllocs()
	for b.Loop() {
		h.record(123456 * time.Nanosecond)
	}
}

func BenchmarkHistogramParallel(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		var h histogram
		for pb.Next() {
			h.record(123456)
		}
	})
}

func BenchmarkHistogramMerge(b *testing.B) {
	var combined, source histogram
	source.record(123456)
	b.ReportAllocs()
	for b.Loop() {
		combined.merge(&source)
	}
}
