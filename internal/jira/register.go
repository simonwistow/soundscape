package jira

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

const (
	defaultInterval = 60 * time.Second
	// minInterval keeps the poll's few searches well inside Jira's rate
	// limits.
	minInterval = 15 * time.Second
	// maxInterval keeps a poll's window, which reaches back about two
	// intervals, inside maxWindow, so without listen= no event falls
	// between two polls.
	maxInterval = maxWindow / 2 * time.Minute
	// minSecret is the shortest webhook secret accepted, in bytes.
	minSecret = 16

	defaultSLA     = "Time to resolution"
	defaultWaiting = "Waiting for support"
)

// projectKey is what a Jira project key can hold.
var projectKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func init() {
	source.Register(source.Kind{
		Kind: spec.Kind{
			Name:           "jira",
			Target:         "SITE",
			OptionalTarget: true,
			Options:        []string{"projects", "interval", "listen", "sla", "waiting", "url"},
			Help:           "Jira Cloud and Jira Service Management issues, polled every interval (default 60s, at least 15s, and at most 30m without listen=); SITE defaults to JIRA_SITE, the email comes from JIRA_EMAIL and the API token from --token or JIRA_API_TOKEN, projects takes keys joined with + (or set JIRA_JQL), and listen= also needs JIRA_WEBHOOK_SECRET",
		},
		Open:   open,
		Events: Events,
	})
}

// open checks the settings and makes no network calls; Run's first poll
// finds out whether the site, credentials and JQL work.
func open(s source.Spec, env source.Env) (source.Source, error) {
	base := s.Target
	if base == "" {
		base = os.Getenv("JIRA_SITE")
	}
	if v, ok := s.Options["url"]; ok {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("jira url %q isn't an http or https URL", v)
		}
		base = v
	}
	if base == "" {
		return nil, errors.New("the jira source needs a site (jira:SITE or JIRA_SITE), such as example.atlassian.net")
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	if u, err := url.Parse(base); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("jira site %q isn't a host or an http or https URL", base)
	}

	email := os.Getenv("JIRA_EMAIL")
	if email == "" {
		return nil, errors.New("the jira source needs the API token's account email in JIRA_EMAIL")
	}
	token := env.Token
	if token == "" {
		token = os.Getenv("JIRA_API_TOKEN")
	}
	if token == "" {
		return nil, errors.New("the jira source needs an API token (--token or JIRA_API_TOKEN)")
	}

	scope, err := scopeOf(s.Options["projects"], os.Getenv("JIRA_JQL"))
	if err != nil {
		return nil, err
	}

	interval := defaultInterval
	if v, ok := s.Options["interval"]; ok {
		interval, err = time.ParseDuration(v)
		if err != nil || interval <= 0 {
			return nil, fmt.Errorf("jira interval %q isn't a duration such as 60s", v)
		}
		if interval < minInterval {
			return nil, fmt.Errorf("jira interval %s is too short; poll no more often than every %s", v, minInterval)
		}
	}

	slas := []string{defaultSLA}
	if v, ok := s.Options["sla"]; ok {
		slas = split(v)
	}
	waiting := defaultWaiting
	if v, ok := s.Options["waiting"]; ok {
		waiting = strings.TrimSpace(v)
	}

	// The secret only ever comes from the environment: main logs the
	// spec, so it mustn't be an option.
	listen, secret := s.Options["listen"], ""
	_, listening := s.Options["listen"]
	if !listening && interval > maxInterval {
		return nil, fmt.Errorf("jira interval %s is too long; without listen=, polls count issue events and can't look back more than %d minutes, so poll at least every %s", s.Options["interval"], maxWindow, maxInterval)
	}
	if listening {
		if listen == "" {
			return nil, errors.New("jira listen= needs an address such as :8789")
		}
		secret = os.Getenv("JIRA_WEBHOOK_SECRET")
		if secret == "" {
			return nil, errors.New("jira listen= needs JIRA_WEBHOOK_SECRET, the secret Jira's webhook or Automation rule sends")
		}
		if len(secret) < minSecret {
			return nil, fmt.Errorf("JIRA_WEBHOOK_SECRET is too short; use at least %d bytes", minSecret)
		}
	}

	return &Source{
		Client:   NewClient(base, email, token),
		Scope:    scope,
		SLAs:     slas,
		Waiting:  waiting,
		Interval: interval,
		Listen:   listen,
		Secret:   secret,
		Verbose:  env.Verbose,
	}, nil
}

// scopeOf is the JQL every query starts from: the projects, quoted, or
// JIRA_JQL as it is. Jira refuses a search with no bounds, so one of
// them must name projects.
func scopeOf(projects, jql string) (string, error) {
	keys := split(projects)
	jql = strings.TrimSpace(jql)
	switch {
	case len(keys) > 0 && jql != "":
		return "", errors.New("the jira source takes projects= or JIRA_JQL, not both")
	case len(keys) == 0 && jql == "":
		return "", errors.New("the jira source's JQL must name projects: give projects=OPS+SUP or set JIRA_JQL, such as project in (OPS, SUP)")
	case jql != "":
		return jql, nil
	}
	quoted := make([]string, len(keys))
	for i, k := range keys {
		if !projectKey.MatchString(k) {
			return "", fmt.Errorf("jira project key %q isn't letters, digits and _", k)
		}
		quoted[i] = quote(k)
	}
	return "project in (" + strings.Join(quoted, ", ") + ")", nil
}

// quote makes s a JQL string.
func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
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
