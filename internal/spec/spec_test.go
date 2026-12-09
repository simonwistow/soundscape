package spec

import (
	"reflect"
	"strings"
	"testing"
)

var set = Set{Flag: "--thing", Noun: "thing", Kinds: []Kind{
	{Name: "plain", Help: "no target, no options"},
	{Name: "opts", Options: []string{"service", "token"}, Help: "options only"},
	{Name: "path", Target: "PATH", Options: []string{"format"}, Help: "a target"},
	{Name: "url", Target: "URL", OptionalTarget: true, Options: []string{"interval"}, Help: "an optional target"},
}}

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Spec
	}{
		{"plain", Spec{Kind: "plain"}},
		{"opts", Spec{Kind: "opts"}},
		{"opts:service=abc", Spec{Kind: "opts", Options: map[string]string{"service": "abc"}}},
		{"opts:service=abc,token=x=y", Spec{Kind: "opts", Options: map[string]string{"service": "abc", "token": "x=y"}}},
		{"path:a.csv", Spec{Kind: "path", Target: "a.csv"}},
		{"path:C:/data/a.csv,format=csv", Spec{Kind: "path", Target: "C:/data/a.csv", Options: map[string]string{"format": "csv"}}},
		// A target that looks like key=value is still the target when the
		// kind must have one.
		{"path:interval=1", Spec{Kind: "path", Target: "interval=1"}},
		{"url", Spec{Kind: "url"}},
		{"url:http://host:9090", Spec{Kind: "url", Target: "http://host:9090"}},
		{"url:http://host:9090,interval=2s", Spec{Kind: "url", Target: "http://host:9090", Options: map[string]string{"interval": "2s"}}},
		{"url:interval=2s", Spec{Kind: "url", Options: map[string]string{"interval": "2s"}}},
		{"url:http://h/?q=1", Spec{Kind: "url", Target: "http://h/?q=1"}},
	} {
		got, err := set.Parse(tc.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", tc.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Parse(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"nope", `--thing nope: unknown thing "nope" (want one of plain, opts, path, url)`},
		{"", `unknown thing ""`},
		{"plain:x", "plain takes no target or options"},
		{"plain:x=1", "plain takes no options"},
		{"opts:abc", `option "abc" isn't key=value`},
		{"opts:region=eu", `unknown option "region" for opts (want service, token)`},
		{"opts:service=a,service=b", `option "service" given twice`},
		{"path", "path needs a target: path:PATH"},
		{"path:", "path needs a target"},
	} {
		_, err := set.Parse(tc.in)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Parse(%q) error = %v, want it to mention %q", tc.in, err, tc.want)
		}
	}
}

func TestStringRoundTrips(t *testing.T) {
	for _, in := range []string{"plain", "opts:service=a,token=b", "path:a.csv,format=csv", "url:http://h:1,interval=2s", "url:interval=2s"} {
		s, err := set.Parse(in)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.String(); got != in {
			t.Errorf("Parse(%q).String() = %q", in, got)
		}
	}
}

func TestHelp(t *testing.T) {
	help := set.Help()
	for _, want := range []string{
		"\n  plain\n",
		"\n  opts[:service=...][,token=...]\n",
		"\n  path:PATH[,format=...]\n",
		"\n  url[:URL][,interval=...]\n",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("Help() lacks %q:\n%s", want, help)
		}
	}
}

// Options every kind takes count as options, not targets, even for a kind
// whose target is optional.
func TestCommonOptions(t *testing.T) {
	common := Set{Flag: "--thing", Noun: "thing", Common: []string{"name"}, CommonHelp: "names it", Kinds: []Kind{
		{Name: "a", Options: []string{"x"}, Help: "options"},
		{Name: "b", Help: "no options"},
		{Name: "c", Target: "URL", OptionalTarget: true, Help: "an optional target"},
	}}
	for _, tc := range []struct {
		in   string
		want Spec
	}{
		{"a:x=1,name=p", Spec{Kind: "a", Options: map[string]string{"x": "1", "name": "p"}}},
		{"b:name=q", Spec{Kind: "b", Options: map[string]string{"name": "q"}}},
		{"c:name=r", Spec{Kind: "c", Options: map[string]string{"name": "r"}}},
		{"c:http://h,name=r", Spec{Kind: "c", Target: "http://h", Options: map[string]string{"name": "r"}}},
	} {
		got, err := common.Parse(tc.in)
		if err != nil {
			t.Errorf("Parse(%q): %v", tc.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Parse(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}
	for _, tc := range []struct{ in, want string }{
		{"a:y=1", `unknown option "y" for a (want x, name)`},
		{"b:y=1", `unknown option "y" for b (want name)`},
	} {
		if _, err := common.Parse(tc.in); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Parse(%q) error = %v, want it to mention %q", tc.in, err, tc.want)
		}
	}
	help := common.Help()
	if n := strings.Count(help, "name="); n != 1 {
		t.Errorf("Help() mentions name= %d times, want once:\n%s", n, help)
	}
	if !strings.Contains(help, "names it") {
		t.Errorf("Help() lacks the common options' help:\n%s", help)
	}
}
