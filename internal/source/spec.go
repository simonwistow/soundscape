package source

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/simonwistow/soundscape/internal/spec"
)

// Spec is one --source (or a mapping's source:), such as wikipedia,
// fastly:service=SID or file:monday.jsonl,loop=true (see package spec for
// the syntax).
type Spec = spec.Spec

// nameOption names a source, to prefix its metrics when there are
// several. Every kind takes it.
const nameOption = "name"

// staleAfterOption says how long a polled source may go without a good
// poll before its data counts as stale (see Watch). Every kind takes it;
// one that doesn't poll never goes stale.
const staleAfterOption = "stale_after"

// Reads says whether a kind of source reads a mapping's metrics, runs its
// queries, or either.
type Reads int

const (
	Metrics Reads = iota
	Queries
	MetricsOrQueries
)

// Env is what a run gives a source to open with.
type Env struct {
	// Queries are the mapping's queries, by input, for a source that
	// Reads Queries. It reads them once, so they can't change live.
	Queries map[string]string
	// Token is --token, for a source with an API token.
	Token   string
	Verbose bool
}

// Kind is one kind of --source, which the package that implements it
// registers in init().
type Kind struct {
	spec.Kind
	Open  func(Spec, Env) (Source, error)
	Reads Reads
	// Mapping names the mapping a source uses when --mappings doesn't
	// say; nil means the one named after the kind.
	Mapping func(Spec) (string, error)
	// Events names the metrics a source of this kind also reports as
	// events (see EventSource), so a run can tell which theme inputs
	// events drive.
	Events []string
}

var kinds = map[string]Kind{}

// Register makes a kind of source available to --source. It panics on a
// name that's taken.
func Register(k Kind) {
	if k.Name == "" || k.Open == nil {
		panic("source: a kind needs a Name and an Open")
	}
	if _, ok := kinds[k.Name]; ok {
		panic(fmt.Sprintf("source: %q registered twice", k.Name))
	}
	kinds[k.Name] = k
}

// Lookup finds a kind of source by name.
func Lookup(name string) (Kind, bool) {
	k, ok := kinds[name]
	return k, ok
}

// set is the registered kinds, sorted, for parsing and help.
func set() spec.Set {
	s := spec.Set{
		Flag: "--source", Noun: "source",
		Common:     []string{nameOption, staleAfterOption},
		CommonHelp: "the name prefixes a source's metrics when there are several (NAME.metric); it defaults to the kind, so two of one kind need one each. stale_after is how long a polled source may go without a good poll before its data counts as stale (default three of its poll intervals)",
	}
	for _, name := range Kinds() {
		s.Kinds = append(s.Kinds, kinds[name].Kind)
	}
	return s
}

// Kinds returns the source kinds' names, sorted.
func Kinds() []string {
	names := make([]string, 0, len(kinds))
	for n := range kinds {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// Help describes every kind of --source, for the flag's usage.
func Help() string { return set().Help() }

// ParseSpec parses one --source value, or a mapping's source:.
func ParseSpec(s string) (Spec, error) { return set().Parse(s) }

// Named is one --source of several, with the name that prefixes its
// metrics: its name= option, else its kind.
type Named struct {
	Name string
	Spec Spec
	// StaleAfter is its stale_after=, or 0 for the default.
	StaleAfter time.Duration
}

// validName is what a name= may be. A dot would be ambiguous, since it
// joins a source's name to its metrics' (sentry.errors).
var validName = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

// ParseSpecs parses every --source value and names each one. name= is
// taken out of the spec, so the source itself never sees it. Two sources
// can't share a name, so two of one kind each need a name=.
func ParseSpecs(values []string) ([]Named, error) {
	var named []Named
	explicit := map[string]bool{}
	for _, v := range values {
		s, err := ParseSpec(v)
		if err != nil {
			return nil, err
		}
		var staleAfter time.Duration
		if sv, ok := s.Options[staleAfterOption]; ok {
			d, err := time.ParseDuration(sv)
			if err != nil || d <= 0 {
				return nil, fmt.Errorf("--source %s: stale_after=%q: want a duration more than 0, such as 3m", v, sv)
			}
			staleAfter = d
			delete(s.Options, staleAfterOption)
			if len(s.Options) == 0 {
				s.Options = nil
			}
		}
		name, ok := s.Options[nameOption]
		if ok {
			if !validName.MatchString(name) {
				return nil, fmt.Errorf("--source %s: name=%q: want lower-case letters, digits, - or _, starting with a letter", v, name)
			}
			delete(s.Options, nameOption)
			if len(s.Options) == 0 {
				s.Options = nil
			}
		} else {
			name = s.Kind
		}
		for _, n := range named {
			if n.Name != name {
				continue
			}
			if !ok && !explicit[name] {
				sep := ","
				if !strings.Contains(v, ":") {
					sep = ":"
				}
				return nil, fmt.Errorf("two %s sources: give each a name=, e.g. %s%sname=NAME", s.Kind, v, sep)
			}
			return nil, fmt.Errorf("two sources are named %q", name)
		}
		explicit[name] = ok
		named = append(named, Named{Name: name, Spec: s, StaleAfter: staleAfter})
	}
	return named, nil
}

// Open opens the source a spec names.
func Open(s Spec, env Env) (Source, error) {
	k, ok := kinds[s.Kind]
	if !ok {
		return nil, fmt.Errorf("unknown source %q (want one of %s)", s.Kind, strings.Join(Kinds(), ", "))
	}
	return k.Open(s, env)
}

// MappingFor names the mapping a source uses when --mappings doesn't say.
func MappingFor(s Spec) (string, error) {
	k, ok := kinds[s.Kind]
	if !ok || k.Mapping == nil {
		return s.Kind, nil
	}
	return k.Mapping(s)
}

func init() {
	Register(Kind{
		Kind: spec.Kind{Name: "simulate", Help: "a built-in, slowly cycling simulation"},
		Open: func(Spec, Env) (Source, error) { return &Simulation{}, nil },
	})
}
