package telemetry

import (
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	source.Register(source.Kind{
		Kind: spec.Kind{Name: "file", Target: "PATH", Options: []string{"format", "logformat", "loop", "speed"}, Help: "replay recorded telemetry - CSV, JSON Lines, Influx line protocol or Prometheus/OpenMetrics text - or count an access log or packet capture, by extension or format=csv|jsonl|influx|prometheus|apache|pcap; logformat= gives an access log's Apache LogFormat if it isn't Common or Combined; loop=true repeats it forever; speed=60 plays an hour in a minute (0.5, half speed)"},
		Open: openFile,
		// A recording of a Prometheus run has its inputs' names.
		Reads:   source.MetricsOrQueries,
		Mapping: fileMapping,
	})
}

// fileMapping is the mapping for a recording: a counted format's metrics
// are of soundscape's own naming, with a mapping to match, but any other
// recording's could be anyone's.
func fileMapping(s source.Spec) (string, error) {
	format := s.Options["format"]
	if format == "" {
		format = FormatOf(s.Target)
	}
	if format != "apache" && format != "pcap" {
		return "", fmt.Errorf("--source %s: say whose metrics the file holds with --mappings, e.g. --mappings fastly", s)
	}
	return format, nil
}

func openFile(s source.Spec, env source.Env) (source.Source, error) {
	var err error
	loop := false
	if v, ok := s.Options["loop"]; ok {
		loop, err = strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("file loop=%q: want true or false", v)
		}
	}
	speed := 1.0
	if v, ok := s.Options["speed"]; ok {
		speed, err = strconv.ParseFloat(strings.TrimSuffix(v, "x"), 64)
		if err != nil || speed <= 0 || math.IsInf(speed, 0) {
			return nil, fmt.Errorf("file speed=%q: want a number above 0, e.g. 60 (an hour a minute) or 0.5", v)
		}
	}
	recording, err := ReadWith(s.Target, Options{
		Format:    s.Options["format"],
		LogFormat: s.Options["logformat"],
	})
	if err != nil {
		return nil, err
	}
	log.Printf("file: %s: %s", s.Target, recording.Describe())
	if speed != 1 {
		length := time.Duration(recording.End()-recording.Start()+1) * time.Second
		log.Printf("file: at %gx, playing in %v", speed, (time.Duration(float64(length) / speed)).Round(time.Second))
	}
	return &Source{Recording: recording, Loop: loop, Speed: speed, Verbose: env.Verbose}, nil
}

func init() {
	output.Register(output.Kind{
		Kind:       spec.Kind{Name: "telemetry", Target: "PATH", Options: []string{"format"}, Help: "record the source's raw metrics each tick to a .jsonl or .csv file (or format=jsonl|csv), for --source file to replay"},
		Open:       openRecorder,
		Offline:    output.Always,
		NoEvents:   true,
		WritesFile: true,
	})
}

// recorder is --output telemetry: it writes each tick's raw metrics.
type recorder struct {
	// Ticks come from the source's goroutine, and Close may come from a
	// signal handler's.
	mu     sync.Mutex
	w      *Writer
	path   string
	failed bool
}

func openRecorder(s output.Spec, _ output.Env) (output.Output, error) {
	w, err := CreateWriter(s.Target, s.Options["format"])
	if err != nil {
		return nil, err
	}
	log.Printf("recording telemetry to %s", s.Target)
	return &recorder{w: w, path: s.Target}, nil
}

func (r *recorder) Send(event.Event) error { return nil }

// OnTick writes a tick. One that fails stops, with a message, and the
// rest of the run carries on.
func (r *recorder) OnTick(ts int64, metrics map[string]float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed {
		return
	}
	if err := r.w.Write(ts, metrics); err != nil {
		log.Printf("telemetry: %v (stopped recording it)", err)
		r.failed = true
	}
}

func (r *recorder) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.w.Close(); err != nil {
		return err
	}
	log.Printf("telemetry: wrote %s", r.path)
	return nil
}
