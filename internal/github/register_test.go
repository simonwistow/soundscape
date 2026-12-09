package github

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

const testSecret = "0123456789abcdef-webhook"

func parse(t *testing.T, v string) source.Spec {
	t.Helper()
	s, err := source.ParseSpec(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func openSource(t *testing.T, v string, env source.Env) (*Source, error) {
	t.Helper()
	src, err := open(parse(t, v), env)
	if err != nil {
		return nil, err
	}
	return src.(*Source), nil
}

func TestOpenNeedsRepos(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "fake-token")
	for _, v := range []string{"github", "github:acme", "github:acme,repos="} {
		_, err := open(parse(t, v), source.Env{})
		if err == nil || !strings.Contains(err.Error(), "repos=") {
			t.Errorf("open(%s): %v, want an error naming repos=", v, err)
		}
	}
}

func TestOpenRepos(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "fake-token")
	s, err := openSource(t, "github:acme,repos=api+web+other-org/app.v2", source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range s.Repos {
		got = append(got, r.FullName())
	}
	if want := "acme/api acme/web other-org/app.v2"; strings.Join(got, " ") != want {
		t.Errorf("repos = %q, want %q", got, want)
	}

	// Bare names need an owner.
	_, err = open(parse(t, "github:repos=api"), source.Env{})
	if err == nil || !strings.Contains(err.Error(), "OWNER") {
		t.Errorf("open(repos=api) without an owner: %v", err)
	}
	if _, err := openSource(t, "github:repos=acme/api", source.Env{}); err != nil {
		t.Errorf("open(repos=acme/api): %v", err)
	}

	for _, v := range []string{
		"github:acme,repos=a/b/c", "github:acme,repos=../x", "github:acme,repos=api+",
		"github:acme,repos=a p i", "github:acme,repos=acme/..", "github:ac_me,repos=api",
		"github:acme,repos=api+api",
	} {
		if _, err := open(parse(t, v), source.Env{}); err == nil {
			t.Errorf("open(%s) accepted it", v)
		}
	}
}

func TestOpenNeedsToken(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "")
	_, err := open(parse(t, "github:acme,repos=api"), source.Env{})
	if err == nil || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("open without a token: %v", err)
	}
	s, err := openSource(t, "github:acme,repos=api", source.Env{Token: "explicit"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Client.Token != "explicit" {
		t.Errorf("token = %q, want the --token one", s.Client.Token)
	}
}

func TestOpenOptions(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "sekrit-token")
	s, err := openSource(t, "github:acme,repos=api", source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Interval != 30*time.Second || s.Client.BaseURL != DefaultURL || s.Repos[0].Branch != "" || s.Listen != "" {
		t.Errorf("defaults = %v, %q, branch %q, listen %q", s.Interval, s.Client.BaseURL, s.Repos[0].Branch, s.Listen)
	}

	s, err = openSource(t, "github:acme,repos=api+app,branch=release/1,interval=1m,url=http://127.0.0.1:9/", source.Env{Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if s.Interval != time.Minute || s.Client.BaseURL != "http://127.0.0.1:9" || !s.Verbose {
		t.Errorf("options = %v, %q, verbose %v", s.Interval, s.Client.BaseURL, s.Verbose)
	}
	for _, r := range s.Repos {
		if r.Branch != "release/1" {
			t.Errorf("%s branch = %q, want release/1", r.FullName(), r.Branch)
		}
	}

	for _, v := range []string{"interval=5s", "interval=0s", "interval=soon", "url=ftp://x", "url=nonsense", "branch="} {
		if _, err := open(parse(t, "github:acme,repos=api,"+v), source.Env{}); err == nil {
			t.Errorf("open(%s) accepted it", v)
		}
	}
	if _, err := open(parse(t, "github:acme,repos=api,interval=10s"), source.Env{}); err != nil {
		t.Errorf("open(interval=10s): %v", err)
	}
}

func TestOpenListenNeedsSecret(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "fake-token")
	t.Setenv("GITHUB_WEBHOOK_SECRET", "")
	_, err := open(parse(t, "github:acme,repos=api,listen=127.0.0.1:8790"), source.Env{})
	if err == nil || !strings.Contains(err.Error(), "GITHUB_WEBHOOK_SECRET") {
		t.Fatalf("open(listen=) without a secret: %v", err)
	}

	t.Setenv("GITHUB_WEBHOOK_SECRET", "fifteen-bytes!!")
	_, err = open(parse(t, "github:acme,repos=api,listen=:8790"), source.Env{})
	if err == nil || !strings.Contains(err.Error(), "16") || strings.Contains(err.Error(), "fifteen") {
		t.Fatalf("open with a 15-byte secret: %v", err)
	}

	t.Setenv("GITHUB_WEBHOOK_SECRET", testSecret)
	s, err := openSource(t, "github:acme,repos=api,listen=127.0.0.1:8790", source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Listen != "127.0.0.1:8790" || s.Secret != testSecret {
		t.Errorf("listen = %q, secret set = %v", s.Listen, s.Secret == testSecret)
	}
	if _, err := open(parse(t, "github:acme,repos=api,listen="), source.Env{}); err == nil {
		t.Error("open accepted an empty listen=")
	}
}

func TestPrintingHidesSecrets(t *testing.T) {
	t.Setenv("GITHUB_TOKEN", "sekrit-token")
	t.Setenv("GITHUB_WEBHOOK_SECRET", testSecret)
	sp := parse(t, "github:acme,repos=api,listen=:8790")
	src, err := open(sp, source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{sp.String(), fmt.Sprint(src), fmt.Sprintf("%v", src)} {
		if strings.Contains(s, testSecret) || strings.Contains(s, "sekrit") {
			t.Errorf("%q shows a secret", s)
		}
	}
}

type refuse struct{ t *testing.T }

func (r refuse) RoundTrip(req *http.Request) (*http.Response, error) {
	r.t.Errorf("open made a request to %s", req.URL)
	return nil, errors.New("no requests")
}

// open checks the spec and nothing more: the first poll finds out
// whether the token and repos work.
func TestOpenMakesNoRequest(t *testing.T) {
	saved := http.DefaultTransport
	http.DefaultTransport = refuse{t}
	t.Cleanup(func() { http.DefaultTransport = saved })
	t.Setenv("GITHUB_TOKEN", "fake-token")
	if _, err := open(parse(t, "github:acme,repos=api+app"), source.Env{}); err != nil {
		t.Fatal(err)
	}
}
