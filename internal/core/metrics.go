package core

// Counter records non-negative increments. With binds ordered, bounded label
// values declared by the implementation; it never accepts SQL or client IDs.
type Counter interface {
	// With binds the catalog's label values in declaration order.
	With(labelValues ...string) Counter
	// Add increments the counter by a non-negative finite value.
	Add(float64)
}

// Histogram observes values, normally durations in seconds. With binds labels.
type Histogram interface {
	// With binds the catalog's label values in declaration order.
	With(labelValues ...string) Histogram
	// Observe records one non-negative finite observation.
	Observe(float64)
}

// Gauge records a current value. With binds labels; Add supports active counts.
type Gauge interface {
	// With binds the catalog's label values in declaration order.
	With(labelValues ...string) Gauge
	// Set replaces the current finite value.
	Set(float64)
	// Add adjusts the current value, including negative changes.
	Add(float64)
}

// Metrics resolves the catalog's instruments without importing a metrics SDK.
// Implementations reject unknown names and unbounded label values locally,
// without panicking or blocking the query path.
type Metrics interface {
	// Counter resolves an increment-only catalog instrument.
	Counter(name string) Counter
	// Histogram resolves a distribution instrument.
	Histogram(name string) Histogram
	// Gauge resolves an instantaneous-value instrument.
	Gauge(name string) Gauge
}

// NoopMetrics disables instrumentation for embedded uses and isolated tests.
type NoopMetrics struct{}

// Counter returns a counter that discards observations.
func (NoopMetrics) Counter(string) Counter { return noopCounter{} }

// Histogram returns a histogram that discards observations.
func (NoopMetrics) Histogram(string) Histogram { return noopHistogram{} }

// Gauge returns a gauge that discards observations.
func (NoopMetrics) Gauge(string) Gauge { return noopGauge{} }

type noopCounter struct{}

func (noopCounter) With(...string) Counter { return noopCounter{} }
func (noopCounter) Add(float64)            {}

type noopHistogram struct{}

func (noopHistogram) With(...string) Histogram { return noopHistogram{} }
func (noopHistogram) Observe(float64)          {}

type noopGauge struct{}

func (noopGauge) With(...string) Gauge { return noopGauge{} }
func (noopGauge) Set(float64)          {}
func (noopGauge) Add(float64)          {}
