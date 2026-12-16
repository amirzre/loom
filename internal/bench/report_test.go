package bench

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) {
	return 0, errors.New("private output error")
}

func TestWriteReportJSONAndText(t *testing.T) {
	result := Result{
		Valid:           true,
		Target:          "localhost:5432",
		Concurrency:     4,
		DurationSeconds: 10,
		ElapsedSeconds:  10,
		Failures:        2,
		Errors:          ErrorCounts{SQL: 2},
	}

	var output bytes.Buffer
	if err := WriteReport(&output, "json", result); err != nil {
		t.Fatal(err)
	}

	decoder := json.NewDecoder(&output)
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		t.Fatal(err)
	}
	if document["success_latency"] != nil ||
		document["successes"] != float64(0) ||
		document["operations_per_second"] != float64(0) {
		t.Fatalf("fabricated success %v", document)
	}
	if err := decoder.Decode(&document); !errors.Is(err, io.EOF) {
		t.Fatal("not one JSON report")
	}

	if err := WriteReport(&output, "text", result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "unavailable") ||
		!strings.Contains(output.String(), "failures: 2") {
		t.Fatal("missing failure/no-sample explanation")
	}

	result.Partial = true
	result.Successes = 1
	result.SuccessLatency = &Latency{
		Count:  1,
		MinNS:  1000000,
		MeanNS: 1000000,
		P50NS:  1000000,
		P95NS:  1000000,
		P99NS:  1000000,
		MaxNS:  1000000,
	}
	output.Reset()
	if err := WriteReport(&output, "text", result); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "PARTIAL") ||
		!strings.Contains(output.String(), "1ms") {
		t.Fatal("partial/units not clear")
	}
}

func TestWriteReportRejectsInvalidAndReportsWriteFailure(t *testing.T) {
	for _, format := range []string{"json", "text"} {
		if err := WriteReport(io.Discard, format, Result{}); err == nil {
			t.Fatal("reported invalid measurement")
		}
		err := WriteReport(brokenWriter{}, format, Result{Valid: true})
		if err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("lost or leaked writer failure")
		}
	}
	if err := WriteReport(io.Discard, "xml", Result{Valid: true}); err == nil {
		t.Fatal("unsupported format")
	}
}
