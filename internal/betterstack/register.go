package betterstack

import (
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

// DefaultURL is the Uptime API's base.
const DefaultURL = "https://incidents.betterstack.com"

// minSecret is the shortest webhook secret accepted, in bytes.
const minSecret = 16

// minInterval keeps the poll well inside the API's rate limits.
const minInterval = 10 * time.Second

func init() {
	source.Register(source.Kind{
		Kind: spec.Kind{
			Name:    "betterstack",
			Options: []string{"interval", "listen", "team", "url"},
			Help:    "Better Stack Uptime monitors, heartbeats and incidents; the token comes from BETTERSTACK_API_TOKEN (or --token), and listen= also needs BETTERSTACK_WEBHOOK_SECRET",
		},
		Open:   open,
		Events: Events,
	})
}

// open builds the source from its spec. It does no network I/O.
func open(s source.Spec, env source.Env) (source.Source, error) {
	tok := env.Token
	if tok == "" {
		tok = os.Getenv("BETTERSTACK_API_TOKEN")
	}
	if tok == "" {
		return nil, fmt.Errorf("the betterstack source needs an Uptime API token (BETTERSTACK_API_TOKEN or --token)")
	}

	interval := 30 * time.Second
	if v, ok := s.Options["interval"]; ok {
		var err error
		interval, err = time.ParseDuration(v)
		if err != nil || interval <= 0 {
			return nil, fmt.Errorf("betterstack interval %q isn't a duration such as 30s", v)
		}
		if interval < minInterval {
			return nil, fmt.Errorf("betterstack interval %s is too short; poll no more often than every %s", interval, minInterval)
		}
	}

	base := DefaultURL
	if v, ok := s.Options["url"]; ok {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("betterstack url %q isn't an http(s) URL", v)
		}
		base = v
	}

	// The secret only ever comes from the environment: main logs the
	// spec, so it mustn't be an option.
	listen, secret := s.Options["listen"], ""
	if _, ok := s.Options["listen"]; ok {
		if listen == "" {
			return nil, fmt.Errorf("betterstack listen= needs an address such as :8788")
		}
		secret = os.Getenv("BETTERSTACK_WEBHOOK_SECRET")
		if secret == "" {
			return nil, fmt.Errorf("betterstack listen= needs BETTERSTACK_WEBHOOK_SECRET, the secret Better Stack's webhook sends")
		}
		if len(secret) < minSecret {
			return nil, fmt.Errorf("BETTERSTACK_WEBHOOK_SECRET is too short; use at least %d bytes", minSecret)
		}
	}

	return &Source{
		Client:   NewClient(base, tok, s.Options["team"]),
		Interval: interval,
		Listen:   listen,
		Secret:   secret,
		Verbose:  env.Verbose,
	}, nil
}
