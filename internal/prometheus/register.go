package prometheus

import (
	"fmt"
	"os"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	source.Register(source.Kind{
		Kind:  spec.Kind{Name: "prometheus", Target: "URL", OptionalTarget: true, Options: []string{"interval"}, Help: "PromQL queries from a mapping, polled every interval (default 1s); URL defaults to PROMETHEUS_URL, else http://localhost:9090"},
		Open:  open,
		Reads: source.Queries,
	})
}

func open(s source.Spec, env source.Env) (source.Source, error) {
	url := s.Target
	if url == "" {
		url = os.Getenv("PROMETHEUS_URL")
	}
	if url == "" {
		url = "http://localhost:9090"
	}
	interval := time.Second
	if v, ok := s.Options["interval"]; ok {
		var err error
		interval, err = time.ParseDuration(v)
		if err != nil || interval <= 0 {
			return nil, fmt.Errorf("prometheus interval %q isn't a duration such as 5s", v)
		}
	}
	return Source{
		Client:   NewClient(url),
		Queries:  env.Queries,
		Interval: interval,
		Verbose:  env.Verbose,
	}, nil
}
