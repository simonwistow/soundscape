package betterstack

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

func parse(t *testing.T, v string) source.Spec {
	t.Helper()
	s, err := source.ParseSpec(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestOpenNeedsToken(t *testing.T) {
	t.Setenv("BETTERSTACK_API_TOKEN", "")
	_, err := open(parse(t, "betterstack"), source.Env{})
	if err == nil || !strings.Contains(err.Error(), "BETTERSTACK_API_TOKEN") {
		t.Fatalf("open without a token: %v", err)
	}
}

// --token wins, and BETTERSTACK_API_TOKEN stands in when it's empty.
func TestOpenToken(t *testing.T) {
	t.Setenv("BETTERSTACK_API_TOKEN", "bs-token")
	src, err := open(parse(t, "betterstack"), source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if got := src.(*Source).Client.Token; got != "bs-token" {
		t.Errorf("token = %q, want the BETTERSTACK_API_TOKEN one", got)
	}

	src, err = open(parse(t, "betterstack"), source.Env{Token: "explicit"})
	if err != nil {
		t.Fatal(err)
	}
	if got := src.(*Source).Client.Token; got != "explicit" {
		t.Errorf("token = %q, want the --token one", got)
	}
}

// --token no longer defaults to FASTLY_API_TOKEN, so a --token that
// matches it was given on purpose.
func TestOpenUsesTokenEqualToFastlys(t *testing.T) {
	t.Setenv("FASTLY_API_TOKEN", "shared")
	t.Setenv("BETTERSTACK_API_TOKEN", "bs-token")
	src, err := open(parse(t, "betterstack"), source.Env{Token: "shared"})
	if err != nil {
		t.Fatal(err)
	}
	if got := src.(*Source).Client.Token; got != "shared" {
		t.Errorf("token = %q, want the --token one", got)
	}
}

func TestOpenRejectsShortInterval(t *testing.T) {
	t.Setenv("BETTERSTACK_API_TOKEN", "tok")
	for _, v := range []string{"interval=5s", "interval=0s", "interval=-1m", "interval=soon"} {
		if _, err := open(parse(t, "betterstack:"+v), source.Env{}); err == nil {
			t.Errorf("open(%s) accepted it", v)
		}
	}
	if _, err := open(parse(t, "betterstack:interval=10s"), source.Env{}); err != nil {
		t.Errorf("open(interval=10s): %v", err)
	}
}

func TestOpenParsesOptions(t *testing.T) {
	t.Setenv("BETTERSTACK_API_TOKEN", "sekrit-token")
	src, err := open(parse(t, "betterstack:interval=45s,team=t123,url=http://127.0.0.1:9/"), source.Env{Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	s := src.(*Source)
	if s.Interval != 45*time.Second {
		t.Errorf("interval = %v", s.Interval)
	}
	if s.Client.Team != "t123" {
		t.Errorf("team = %q", s.Client.Team)
	}
	if s.Client.BaseURL != "http://127.0.0.1:9" {
		t.Errorf("url = %q", s.Client.BaseURL)
	}
	if !s.Verbose {
		t.Error("verbose not passed on")
	}
	if strings.Contains(fmt.Sprint(s), "sekrit") || strings.Contains(fmt.Sprintf("%+v", s.Client), "sekrit") {
		t.Error("printing the source shows the token")
	}

	src, err = open(parse(t, "betterstack"), source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	s = src.(*Source)
	if s.Interval != 30*time.Second || s.Client.BaseURL != "https://incidents.betterstack.com" || s.Client.Team != "" {
		t.Errorf("defaults = %v, %q, %q", s.Interval, s.Client.BaseURL, s.Client.Team)
	}

	if _, err := open(parse(t, "betterstack:url=ftp://x"), source.Env{}); err == nil {
		t.Error("open accepted a non-HTTP url")
	}
}

func TestRegistered(t *testing.T) {
	k, ok := source.Lookup("betterstack")
	if !ok {
		t.Fatal("betterstack isn't registered")
	}
	if k.Reads != source.Metrics || k.Mapping != nil {
		t.Errorf("kind = %+v", k)
	}
	if name, _ := source.MappingFor(parse(t, "betterstack")); name != "betterstack" {
		t.Errorf("mapping = %q", name)
	}
}
