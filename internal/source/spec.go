package source

import (
	"fmt"
	"slices"
	"strings"

	"github.com/simonwistow/soundscape/internal/spec"
)

// Spec is one --source (or a mapping's source:), such as wikipedia,
// fastly:service=SID or file:monday.jsonl,loop=true (see package spec for
// the syntax).
type Spec = spec.Spec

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
	s := spec.Set{Flag: "--source", Noun: "source"}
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
