// Package mapping binds a data source's raw metrics to a theme's abstract
// inputs. Themes only ever see named 0..1 values ("activity", "trouble",
// ...); a mapping file says which of a source's metrics feeds each input,
// and how to condition it (smoothing, normalisation), since the right
// scale depends entirely on the source - Wikipedia's ~20 edits/s and a
// CDN's 5000 req/s can't share a range. The source itself is --source's;
// it picks the mapping named after it unless --mappings picks another.
//
//	inputs:
//	  activity:
//	    metric: requests
//	    smoothing: 8
//	    normalise: { min: 1, max: 5000 }
//
// An input can combine several metrics into one, by their max, their sum
// or their mean, before smoothing and normalising. For max and sum a
// metric missing from a tick reads as 0; mean averages only the metrics
// the tick has, so a source that hasn't reported yet doesn't count.
//
//	threat:
//	  metrics: [sentry.alerts_critical, betterstack.monitors_down]
//	  combine: max
//
// For the prometheus source an input gives a PromQL `query` instead of a
// `metric`.
package mapping

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"sort"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/simonwistow/soundscape/internal/source"

	"github.com/simonwistow/soundscape/internal/metrics"
)

type Mapping struct {
	Inputs map[string]Input `yaml:"inputs"`
}

type Input struct {
	Metric    string   `yaml:"metric"`
	Metrics   []string `yaml:"metrics"`
	Combine   string   `yaml:"combine"`
	Query     string   `yaml:"query"`
	Smoothing float64  `yaml:"smoothing"`
	Normalise *Range   `yaml:"normalise"`
}

type Range struct {
	Min float64 `yaml:"min"`
	Max float64 `yaml:"max"`
}

// Load reads the mapping at file in fsys (assets.Disk{} for the
// filesystem; assets.Mapping finds one by name).
func Load(fsys fs.FS, file string) (Mapping, error) {
	b, err := fs.ReadFile(fsys, file)
	if err != nil {
		return Mapping{}, err
	}
	// A mapping used to name its source; now --source does.
	var keys map[string]any
	if err := yaml.Unmarshal(b, &keys); err == nil {
		if _, ok := keys["source"]; ok {
			return Mapping{}, fmt.Errorf("%s: a mapping no longer names its source; remove source:, and pick the source with --source", file)
		}
	}

	// Strictly, so a misspelt key is an error rather than ignored.
	var m Mapping
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&m); err != nil && !errors.Is(err, io.EOF) {
		return Mapping{}, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}

// Validate reports problems with a mapping on its own; Unbound checks it
// against a theme.
func Validate(m Mapping) []error {
	var errs []error
	if len(m.Inputs) == 0 {
		errs = append(errs, fmt.Errorf("mapping defines no inputs"))
	}
	for _, name := range m.InputNames() {
		in := m.Inputs[name]
		var given []string
		if in.Metric != "" {
			given = append(given, "a metric")
		}
		if len(in.Metrics) > 0 {
			given = append(given, "metrics")
		}
		if strings.TrimSpace(in.Query) != "" {
			given = append(given, "a query")
		}
		switch {
		case len(given) == 0:
			errs = append(errs, fmt.Errorf("%s: input has no metric, metrics or (for prometheus) query", name))
		case len(given) > 1:
			errs = append(errs, fmt.Errorf("%s: input has both %s; give one", name, strings.Join(given, " and ")))
		}
		errs = append(errs, validateCombine(name, in)...)
		if in.Normalise != nil && in.Normalise.Min >= in.Normalise.Max {
			errs = append(errs, fmt.Errorf("%s: invalid normalise range: min (%v) >= max (%v)",
				name, in.Normalise.Min, in.Normalise.Max))
		}
	}
	return errs
}

// validateCombine checks an input's metrics: and combine:.
func validateCombine(name string, in Input) []error {
	if len(in.Metrics) == 0 {
		if in.Combine != "" {
			return []error{fmt.Errorf("%s: combine is for metrics:, a list of metrics to combine", name)}
		}
		return nil
	}
	var errs []error
	switch in.Combine {
	case "max", "sum", "mean":
	case "":
		errs = append(errs, fmt.Errorf("%s: metrics need a combine: max, sum or mean", name))
	default:
		errs = append(errs, fmt.Errorf("%s: combine %q: want max, sum or mean", name, in.Combine))
	}
	seen := map[string]bool{}
	for _, metric := range in.Metrics {
		switch {
		case metric == "":
			errs = append(errs, fmt.Errorf("%s: metrics has an empty entry", name))
		case seen[metric]:
			errs = append(errs, fmt.Errorf("%s: metrics lists %s twice", name, metric))
		}
		seen[metric] = true
	}
	return errs
}

// CheckSource reports what keeps a mapping from working with a kind of
// source: whether its inputs are the metrics or the queries the source
// Reads (a recording may hold either: a Prometheus run's results are
// recorded under their inputs' names).
func CheckSource(m Mapping, k source.Kind) []error {
	var errs []error
	for _, name := range m.InputNames() {
		in := m.Inputs[name]
		switch {
		case k.Reads == source.Queries && len(in.Metrics) > 0:
			errs = append(errs, fmt.Errorf("%s: the %s source needs a query, not metrics", name, k.Name))
		case k.Reads == source.Queries && in.Query == "":
			errs = append(errs, fmt.Errorf("%s: the %s source needs a query, not a metric", name, k.Name))
		case k.Reads == source.Metrics && in.Query != "":
			errs = append(errs, fmt.Errorf("%s: the %s source needs a metric, not a query", name, k.Name))
		}
	}
	return errs
}

// CheckSources reports what keeps a mapping from working with several
// sources at once, by their names: each metric has to start with one of
// them and a dot (sentry.errors), as source.Merge names them, and none of
// the sources runs queries.
func CheckSources(m Mapping, names []string) []error {
	prefixes := make([]string, len(names))
	for i, n := range names {
		prefixes[i] = n + "."
	}
	var errs []error
	for _, name := range m.InputNames() {
		in := m.Inputs[name]
		if in.Query != "" {
			errs = append(errs, fmt.Errorf("%s: several sources need metrics, not a query", name))
		}
		for _, metric := range in.MetricNames() {
			if !slices.ContainsFunc(prefixes, func(p string) bool {
				return strings.HasPrefix(metric, p) && len(metric) > len(p)
			}) {
				errs = append(errs, fmt.Errorf("%s: metric %s has no source prefix (want one of %s)",
					name, metric, strings.Join(prefixes, ", ")))
			}
		}
	}
	return errs
}

// MetricNames returns the metrics an input reads: its metric, or its
// metrics. An input with a query reads none.
func (in Input) MetricNames() []string {
	if len(in.Metrics) > 0 {
		return in.Metrics
	}
	if in.Metric != "" {
		return []string{in.Metric}
	}
	return nil
}

// Unbound returns the inputs a theme uses that the mapping doesn't provide.
// Those would read as a constant 0, which is almost always a typo or a
// mismatched theme/mapping pair rather than intent.
func Unbound(m Mapping, themeInputs []string) []string {
	var missing []string
	for _, name := range themeInputs {
		if _, ok := m.Inputs[name]; !ok {
			missing = append(missing, name)
		}
	}
	return missing
}

// InputNames returns the mapping's input names in a stable order.
func (m Mapping) InputNames() []string {
	names := make([]string, 0, len(m.Inputs))
	for name := range m.Inputs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Queries returns input name -> PromQL for the prometheus source, whose
// results come back keyed by input name (see Conditioner.Apply).
func (m Mapping) Queries() map[string]string {
	q := make(map[string]string, len(m.Inputs))
	for name, in := range m.Inputs {
		q[name] = in.Query
	}
	return q
}

// Conditioner turns one tick of raw source metrics into theme inputs:
// each input's metric is smoothed and normalised into 0..1. It's safe for
// concurrent Apply and Reload (the latter from hot reload).
type Conditioner struct {
	mu        sync.Mutex
	mapping   Mapping
	smoothers map[string]*metrics.Smoother
}

func NewConditioner(m Mapping) *Conditioner {
	return &Conditioner{mapping: m, smoothers: buildSmoothers(m, nil)}
}

// Reload swaps in a new mapping, keeping the running smoothed value of any
// input that's still present under the same name and smoothing.
func (c *Conditioner) Reload(m Mapping) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.smoothers = buildSmoothers(m, c.smoothers)
	c.mapping = m
}

func (c *Conditioner) Apply(raw map[string]float64) map[string]float64 {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make(map[string]float64, len(c.mapping.Inputs))
	for name, in := range c.mapping.Inputs {
		var v float64
		switch {
		case len(in.Metrics) > 0:
			v = combine(in, raw)
		case in.Metric != "":
			v = raw[in.Metric]
		default:
			// Prometheus results, live or recorded, come keyed by input
			// name.
			v = raw[name]
		}
		v = c.smoothers[name].Update(v)
		if in.Normalise != nil {
			v = metrics.LogNormalise(v, in.Normalise.Min, in.Normalise.Max)
		}
		out[name] = v
	}
	return out
}

// combine reads an input's metrics and combines them. For max and sum a
// missing metric reads as 0; mean leaves it out, and is 0 with none.
func combine(in Input, raw map[string]float64) float64 {
	if in.Combine == "mean" {
		var sum float64
		n := 0
		for _, metric := range in.Metrics {
			if v, ok := raw[metric]; ok {
				sum += v
				n++
			}
		}
		if n == 0 {
			return 0
		}
		return sum / float64(n)
	}
	var out float64
	for i, metric := range in.Metrics {
		v := raw[metric]
		switch {
		case in.Combine == "sum":
			out += v
		case i == 0 || v > out:
			out = v
		}
	}
	return out
}

func buildSmoothers(m Mapping, previous map[string]*metrics.Smoother) map[string]*metrics.Smoother {
	s := make(map[string]*metrics.Smoother, len(m.Inputs))
	for name, in := range m.Inputs {
		if existing, ok := previous[name]; ok && existing.Seconds() == effectiveSmoothing(in) {
			s[name] = existing
			continue
		}
		s[name] = metrics.NewSmoother(effectiveSmoothing(in))
	}
	return s
}

func effectiveSmoothing(in Input) float64 {
	if in.Smoothing <= 1 {
		return 1
	}
	return in.Smoothing
}

// Route returns the inputs that read metric, in a stable order, for an
// event to play on. An input combining several metrics hears the events
// of each: combine: max takes the larger rate within a tick, but it
// doesn't merge events, so one outage reported by two sources plays
// twice.
func (c *Conditioner) Route(metric string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, name := range c.mapping.InputNames() {
		if slices.Contains(c.mapping.Inputs[name].MetricNames(), metric) {
			out = append(out, name)
		}
	}
	return out
}

// EventInputs returns the inputs, in a stable order, that read at least
// one of eventMetrics: the inputs events drive. An event-driven sound on
// such an input ignores its rate, so any other metric it reads is lost.
func EventInputs(m Mapping, eventMetrics []string) []string {
	var out []string
	for _, name := range m.InputNames() {
		if slices.ContainsFunc(m.Inputs[name].MetricNames(), func(metric string) bool {
			return slices.Contains(eventMetrics, metric)
		}) {
			out = append(out, name)
		}
	}
	return out
}
