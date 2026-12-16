package bench

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"time"
)

// WriteReport writes exactly one text or JSON benchmark report to w. Invalid
// measurements cannot be rendered. Output failures return safe diagnostics.
func WriteReport(w io.Writer, format string, r Result) error {
	if !r.Valid {
		return safeError("no valid measurement", "configuration", nil)
	}

	var data []byte
	switch format {
	case "json":
		encoded, err := json.Marshal(r)
		if err != nil {
			return safeError("encode report failed", "output", err)
		}
		data = append(encoded, '\n')

	case "text":
		state := "complete"
		if r.Partial {
			state = "PARTIAL — interrupted or aborted"
		}

		var report bytes.Buffer
		_, _ = fmt.Fprintf(&report, "Benchmark %s\n", state)
		_, _ = fmt.Fprintf(
			&report,
			"Target: %s | concurrency: %d | protocol: unprepared extended\n",
			r.Target,
			r.Concurrency,
		)
		_, _ = fmt.Fprintf(
			&report,
			"Requested: %s | warm-up: %s | measured (including drain): %s\n",
			time.Duration(r.DurationSeconds*float64(time.Second)),
			time.Duration(r.WarmupSeconds*float64(time.Second)),
			time.Duration(r.ElapsedSeconds*float64(time.Second)),
		)
		_, _ = fmt.Fprintf(
			&report,
			"Successes: %d | failures: %d | canceled in-flight: %d\n",
			r.Successes,
			r.Failures,
			r.Canceled,
		)
		_, _ = fmt.Fprintf(
			&report,
			"Throughput: %.2f successful ops/s\n",
			r.OperationsPerSecond,
		)
		_, _ = fmt.Fprintf(
			&report,
			"Failures: sql=%d timeout=%d connection=%d\n",
			r.Errors.SQL,
			r.Errors.Timeout,
			r.Errors.Connection,
		)

		for _, entry := range []struct {
			name    string
			latency *Latency
		}{
			{"Successful latency", r.SuccessLatency},
			{"Failed latency", r.FailureLatency},
		} {
			if entry.latency == nil {
				_, _ = fmt.Fprintf(&report, "%s: unavailable (no samples)\n", entry.name)
				continue
			}

			latency := entry.latency
			_, _ = fmt.Fprintf(
				&report,
				"%s: min=%s mean=%s p50=%s p95=%s p99=%s max=%s\n",
				entry.name,
				time.Duration(latency.MinNS),
				time.Duration(latency.MeanNS),
				time.Duration(latency.P50NS),
				time.Duration(latency.P95NS),
				time.Duration(latency.P99NS),
				time.Duration(latency.MaxNS),
			)
		}
		_, _ = fmt.Fprintln(
			&report,
			"Quantiles: bucket upper bounds, <=1.6% + 1ns; closed-loop workload.",
		)
		data = report.Bytes()

	default:
		return safeError("format must be text or json", "configuration", nil)
	}

	written, err := w.Write(data)
	if err != nil {
		return safeError("write report failed", "output", err)
	}
	if written != len(data) {
		return safeError("write report incomplete", "output", io.ErrShortWrite)
	}
	return nil
}
