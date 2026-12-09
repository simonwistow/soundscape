package source

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	open := func(Spec, Env) (Source, error) { return fakeSource{}, nil }
	Register(Kind{Kind: spec.Kind{Name: "k1", Target: "T", OptionalTarget: true, Help: "a test kind"}, Open: open})
	Register(Kind{Kind: spec.Kind{Name: "k2", Options: []string{"x"}, Help: "a test kind"}, Open: open})
}

type fakeSource struct{}

func (fakeSource) Run(ctx context.Context, _ Emit) error { <-ctx.Done(); return ctx.Err() }

func TestParseSpecs(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want []Named
	}{
		{[]string{"k1:t", "k2"}, []Named{{Name: "k1", Spec: Spec{Kind: "k1", Target: "t"}}, {Name: "k2", Spec: Spec{Kind: "k2"}}}},
		{[]string{"k1:a,name=prod", "k1:b,name=test"}, []Named{
			{Name: "prod", Spec: Spec{Kind: "k1", Target: "a"}},
			{Name: "test", Spec: Spec{Kind: "k1", Target: "b"}},
		}},
		// The target is optional, so name= is an option, not the target.
		{[]string{"k1:name=p", "k2:x=1,name=q"}, []Named{
			{Name: "p", Spec: Spec{Kind: "k1"}},
			{Name: "q", Spec: Spec{Kind: "k2", Options: map[string]string{"x": "1"}}},
		}},
		{[]string{"k2:name=solo"}, []Named{{Name: "solo", Spec: Spec{Kind: "k2"}}}},
	} {
		got, err := ParseSpecs(tc.in)
		if err != nil {
			t.Errorf("ParseSpecs(%q): %v", tc.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseSpecs(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestParseSpecsErrors(t *testing.T) {
	for _, tc := range []struct {
		in   []string
		want string
	}{
		{[]string{"k1:a", "k1:b"}, "two k1 sources: give each a name=, e.g. k1:b,name=NAME"},
		{[]string{"k2", "k2"}, "e.g. k2:name=NAME"},
		{[]string{"k1:name=p", "k2:name=p"}, `two sources are named "p"`},
		{[]string{"k1", "k2:name=k1"}, `two sources are named "k1"`},
		{[]string{"k1:name=a.b"}, "name"},
		{[]string{"k1:name=Prod"}, "name"},
		{[]string{"k1:name=1x"}, "name"},
		{[]string{"k1:name="}, "name"},
		{[]string{"nope"}, "unknown source"},
	} {
		_, err := ParseSpecs(tc.in)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ParseSpecs(%q) error = %v, want it to mention %q", tc.in, err, tc.want)
		}
	}
}

func TestHelpMentionsName(t *testing.T) {
	if n := strings.Count(Help(), "name="); n != 1 {
		t.Errorf("Help() mentions name= %d times, want once:\n%s", n, Help())
	}
}
