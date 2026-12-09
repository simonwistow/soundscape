package sentry

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

// DefaultURL is Sentry's EU region; US organisations use https://sentry.io.
const DefaultURL = "https://de.sentry.io"

const (
	defaultInterval = 30 * time.Second
	minInterval     = 10 * time.Second
)

func init() {
	source.Register(source.Kind{
		Kind: spec.Kind{
			Name:           "sentry",
			Target:         "ORG",
			OptionalTarget: true,
			Options:        []string{"project", "environment", "interval", "listen", "url"},
			Help:           "Sentry's events API, polled every interval (default 30s, at least 10s); ORG defaults to SENTRY_ORG, the token (org:read) comes from --token or SENTRY_AUTH_TOKEN, project and environment take several joined with +, and url defaults to " + DefaultURL,
		},
		Open:   open,
		Events: Events,
	})
}

// open checks the options and makes no network calls; Run's first poll
// finds out whether the organisation and token work.
func open(s source.Spec, env source.Env) (source.Source, error) {
	org := s.Target
	if org == "" {
		org = os.Getenv("SENTRY_ORG")
	}
	if org == "" {
		return nil, errors.New("the sentry source needs an organisation (sentry:ORG or SENTRY_ORG)")
	}
	token := env.Token
	if token == "" {
		token = os.Getenv("SENTRY_AUTH_TOKEN")
	}
	if token == "" {
		return nil, errors.New("the sentry source needs a token with org:read (--token or SENTRY_AUTH_TOKEN)")
	}

	base := DefaultURL
	if v, ok := s.Options["url"]; ok {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("sentry url %q isn't an http or https URL such as %s", v, DefaultURL)
		}
		base = strings.TrimRight(v, "/")
	}

	interval := defaultInterval
	if v, ok := s.Options["interval"]; ok {
		var err error
		interval, err = time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("sentry interval %q isn't a duration such as 30s", v)
		}
		if interval < minInterval {
			return nil, fmt.Errorf("sentry interval %s is too short (at least %s)", v, minInterval)
		}
	}

	src := &Source{
		BaseURL:      base,
		Org:          org,
		Token:        token,
		Projects:     split(s.Options["project"]),
		Environments: split(s.Options["environment"]),
		Interval:     interval,
		Listen:       s.Options["listen"],
		Verbose:      env.Verbose,
	}
	if src.Listen != "" {
		src.secret = os.Getenv("SENTRY_CLIENT_SECRET")
		if src.secret == "" {
			return nil, errors.New("the sentry source's listen= needs the integration's client secret in SENTRY_CLIENT_SECRET, to check webhooks")
		}
	}
	return src, nil
}

// split splits a +-joined option, as wikipedia's wikis= is.
func split(v string) []string {
	var out []string
	for _, p := range strings.Split(v, "+") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
