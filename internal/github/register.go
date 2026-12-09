package github

import (
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

// DefaultURL is GitHub's REST API.
const DefaultURL = "https://api.github.com"

// minSecret is the shortest webhook secret accepted, in bytes.
const minSecret = 16

const (
	defaultInterval = 30 * time.Second
	// minInterval keeps the poll well inside the hourly rate limit: two
	// calls per repo per poll.
	minInterval = 10 * time.Second
)

// GitHub's rules for names, near enough: an owner is letters, digits
// and hyphens, and a repo may also have dots and underscores.
var (
	ownerName = regexp.MustCompile(`^[A-Za-z0-9-]+$`)
	repoName  = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

func init() {
	source.Register(source.Kind{
		Kind: spec.Kind{
			Name:           "github",
			Target:         "OWNER",
			OptionalTarget: true,
			Options:        []string{"repos", "branch", "interval", "listen", "url"},
			Help:           "GitHub Actions workflow runs, polled every interval (default 30s, at least 10s); repos takes several joined with +, each name (with OWNER) or owner/name, and branch defaults to each repo's default branch; the token comes from --token or GITHUB_TOKEN, and listen= also needs GITHUB_WEBHOOK_SECRET",
		},
		Open:   open,
		Events: Events,
	})
}

// Repo is one watched repository and the branch whose builds can go red.
type Repo struct {
	Owner, Name string
	// Branch is branch=, or "" until startup reads the default branch.
	Branch string
}

func (r Repo) FullName() string { return r.Owner + "/" + r.Name }

// open builds the source from its spec. It does no network I/O; the
// first poll finds out whether the token and repos work.
func open(s source.Spec, env source.Env) (source.Source, error) {
	repos, err := parseRepos(s.Target, s.Options["repos"])
	if err != nil {
		return nil, err
	}

	tok := env.Token
	if tok == "" {
		tok = os.Getenv("GITHUB_TOKEN")
	}
	if tok == "" {
		return nil, fmt.Errorf("the github source needs a token with Actions read access (GITHUB_TOKEN or --token)")
	}

	if v, ok := s.Options["branch"]; ok {
		if strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("github branch= needs a branch name, or leave it out for each repo's default branch")
		}
		for i := range repos {
			repos[i].Branch = v
		}
	}

	interval := defaultInterval
	if v, ok := s.Options["interval"]; ok {
		interval, err = time.ParseDuration(v)
		if err != nil || interval <= 0 {
			return nil, fmt.Errorf("github interval %q isn't a duration such as 30s", v)
		}
		if interval < minInterval {
			return nil, fmt.Errorf("github interval %s is too short; poll no more often than every %s", interval, minInterval)
		}
	}

	base := DefaultURL
	if v, ok := s.Options["url"]; ok {
		u, err := url.Parse(v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, fmt.Errorf("github url %q isn't an http(s) URL such as %s", v, DefaultURL)
		}
		base = v
	}

	// The secret only ever comes from the environment: main logs the
	// spec, so it mustn't be an option.
	listen, secret := s.Options["listen"], ""
	if _, ok := s.Options["listen"]; ok {
		if listen == "" {
			return nil, fmt.Errorf("github listen= needs an address such as :8790")
		}
		secret = os.Getenv("GITHUB_WEBHOOK_SECRET")
		if secret == "" {
			return nil, fmt.Errorf("github listen= needs GITHUB_WEBHOOK_SECRET, the secret the webhook is set up with")
		}
		if len(secret) < minSecret {
			return nil, fmt.Errorf("GITHUB_WEBHOOK_SECRET is too short; use at least %d bytes", minSecret)
		}
	}

	return &Source{
		Client:   NewClient(base, tok),
		Repos:    repos,
		Interval: interval,
		Listen:   listen,
		Secret:   secret,
		Verbose:  env.Verbose,
	}, nil
}

// parseRepos reads repos=, '+'-separated, each name or owner/name.
func parseRepos(owner, list string) ([]Repo, error) {
	if list == "" {
		return nil, fmt.Errorf("the github source needs repos=, such as github:OWNER,repos=api+web or repos=owner/api")
	}
	if owner != "" && !ownerName.MatchString(owner) {
		return nil, fmt.Errorf("github owner %q isn't a GitHub user or organisation name", owner)
	}
	var repos []Repo
	seen := map[string]bool{}
	for _, entry := range strings.Split(list, "+") {
		o, name, hasOwner := strings.Cut(entry, "/")
		if !hasOwner {
			o, name = owner, entry
			if o == "" {
				return nil, fmt.Errorf("github repo %q needs an owner: write owner/%s, or github:OWNER", entry, entry)
			}
		}
		if !ownerName.MatchString(o) || !repoName.MatchString(name) || name == "." || name == ".." {
			return nil, fmt.Errorf("github repo %q isn't name or owner/name", entry)
		}
		r := Repo{Owner: o, Name: name}
		key := strings.ToLower(r.FullName())
		if seen[key] {
			return nil, fmt.Errorf("github repo %s is listed twice", r.FullName())
		}
		seen[key] = true
		repos = append(repos, r)
	}
	return repos, nil
}
