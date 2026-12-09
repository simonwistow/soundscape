package jira

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

const (
	testEmail  = "someone@example.com"
	testToken  = "fake-jira-token"
	testSecret = "0123456789abcdef-webhook"
)

func parse(t *testing.T, v string) source.Spec {
	t.Helper()
	s, err := source.ParseSpec(v)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// setEnv sets every variable the source reads, so a test starts from a
// known place whatever the shell has.
func setEnv(t *testing.T, site, email, token, jql, secret string) {
	t.Helper()
	t.Setenv("JIRA_SITE", site)
	t.Setenv("JIRA_EMAIL", email)
	t.Setenv("JIRA_API_TOKEN", token)
	t.Setenv("JIRA_JQL", jql)
	t.Setenv("JIRA_WEBHOOK_SECRET", secret)
}

func openJira(t *testing.T, v string, env source.Env) (*Source, error) {
	t.Helper()
	src, err := open(parse(t, v), env)
	if err != nil {
		return nil, err
	}
	return src.(*Source), nil
}

func TestOpenRefuses(t *testing.T) {
	for _, tc := range []struct {
		name, spec              string
		site, email, token, jql string
		secret                  string
		want                    string
	}{
		{"no site", "jira:projects=OPS", "", testEmail, testToken, "", "", "JIRA_SITE"},
		{"no email", "jira:example.atlassian.net,projects=OPS", "", "", testToken, "", "", "JIRA_EMAIL"},
		{"no token", "jira:example.atlassian.net,projects=OPS", "", testEmail, "", "", "", "JIRA_API_TOKEN"},
		{"no scope", "jira:example.atlassian.net", "", testEmail, testToken, "", "", "must name projects"},
		{"both scopes", "jira:example.atlassian.net,projects=OPS", "", testEmail, testToken, "project = OPS", "", "not both"},
		{"bad project key", `jira:example.atlassian.net,projects=OPS+a"b`, "", testEmail, testToken, "", "", "project key"},
		{"short interval", "jira:example.atlassian.net,projects=OPS,interval=10s", "", testEmail, testToken, "", "", "15s"},
		{"bad interval", "jira:example.atlassian.net,projects=OPS,interval=soon", "", testEmail, testToken, "", "", "duration"},
		{"long interval", "jira:example.atlassian.net,projects=OPS,interval=31m", "", testEmail, testToken, "", "", "30m"},
		{"listen without secret", "jira:example.atlassian.net,projects=OPS,listen=:8789", "", testEmail, testToken, "", "", "JIRA_WEBHOOK_SECRET"},
		{"short secret", "jira:example.atlassian.net,projects=OPS,listen=:8789", "", testEmail, testToken, "", "fifteen-bytes!!", "16"},
		{"empty listen", "jira:example.atlassian.net,projects=OPS,listen=", "", testEmail, testToken, "", testSecret, "address"},
		{"ftp url", "jira:example.atlassian.net,projects=OPS,url=ftp://x", "", testEmail, testToken, "", "", "http"},
		{"ftp site", "jira:ftp://example.atlassian.net,projects=OPS", "", testEmail, testToken, "", "", "http"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setEnv(t, tc.site, tc.email, tc.token, tc.jql, tc.secret)
			_, err := openJira(t, tc.spec, source.Env{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("open(%s) = %v, want an error mentioning %q", tc.spec, err, tc.want)
			}
			for _, secret := range []string{testToken, "fifteen-bytes", testSecret} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error %q shows a secret", err)
				}
			}
		})
	}
}

func TestOpenDefaults(t *testing.T) {
	setEnv(t, "example.atlassian.net", testEmail, testToken, "", "")
	s, err := openJira(t, "jira:projects=OPS+SUP", source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Client.BaseURL != "https://example.atlassian.net" {
		t.Errorf("base URL = %q, want https:// added to JIRA_SITE", s.Client.BaseURL)
	}
	if s.Client.Email != testEmail || s.Client.Token != testToken {
		t.Errorf("credentials not taken from JIRA_EMAIL and JIRA_API_TOKEN")
	}
	if s.Interval != 60*time.Second {
		t.Errorf("interval = %v, want 60s", s.Interval)
	}
	if want := `project in ("OPS", "SUP")`; s.Scope != want {
		t.Errorf("scope = %q, want %q", s.Scope, want)
	}
	if len(s.SLAs) != 1 || s.SLAs[0] != "Time to resolution" {
		t.Errorf("SLAs = %q, want [Time to resolution]", s.SLAs)
	}
	if s.Waiting != "Waiting for support" {
		t.Errorf("waiting = %q", s.Waiting)
	}
	if s.Listen != "" || s.Secret != "" {
		t.Errorf("listen %q set without listen=", s.Listen)
	}
}

func TestOpenOptions(t *testing.T) {
	setEnv(t, "ignored.atlassian.net", testEmail, "env-token", "project = OPS AND labels = soundscape", testSecret)
	s, err := openJira(t, "jira:https://example.atlassian.net/,interval=2m,listen=127.0.0.1:8789,sla=Time to first response+Time to resolution,waiting=Awaiting us", source.Env{Token: "flag-token", Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if s.Client.BaseURL != "https://example.atlassian.net" {
		t.Errorf("base URL = %q, want the target, without the slash", s.Client.BaseURL)
	}
	if s.Client.Token != "flag-token" {
		t.Errorf("token = %q, want --token's", s.Client.Token)
	}
	if s.Scope != "project = OPS AND labels = soundscape" {
		t.Errorf("scope = %q, want JIRA_JQL", s.Scope)
	}
	if s.Interval != 2*time.Minute || s.Listen != "127.0.0.1:8789" || s.Secret != testSecret || !s.Verbose {
		t.Errorf("interval %v, listen %q, secret set %v, verbose %v", s.Interval, s.Listen, s.Secret == testSecret, s.Verbose)
	}
	if strings.Join(s.SLAs, "|") != "Time to first response|Time to resolution" {
		t.Errorf("SLAs = %q", s.SLAs)
	}
	if s.Waiting != "Awaiting us" {
		t.Errorf("waiting = %q", s.Waiting)
	}

	// url= replaces the site, for a scoped token through api.atlassian.com.
	s, err = openJira(t, "jira:url=https://api.atlassian.com/ex/jira/abc-123,sla=,waiting=", source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Client.BaseURL != "https://api.atlassian.com/ex/jira/abc-123" {
		t.Errorf("base URL = %q, want url=", s.Client.BaseURL)
	}
	if len(s.SLAs) != 0 || s.Waiting != "" {
		t.Errorf("empty sla= and waiting= should turn them off: %q, %q", s.SLAs, s.Waiting)
	}
}

func TestStringHidesCredentials(t *testing.T) {
	setEnv(t, "example.atlassian.net", testEmail, testToken, "", testSecret)
	sp := parse(t, "jira:projects=OPS,listen=:8789")
	src, err := open(sp, source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{sp.String(), fmt.Sprint(src), fmt.Sprintf("%v", src), src.(*Source).Client.String()} {
		for _, secret := range []string{testToken, testEmail, testSecret} {
			if strings.Contains(s, secret) {
				t.Errorf("%q shows %q", s, secret)
			}
		}
	}
	if !strings.Contains(fmt.Sprint(src), "example.atlassian.net") {
		t.Errorf("String() = %q, want the site", src)
	}
}

type failTransport struct{ t *testing.T }

func (f failTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	f.t.Errorf("open made a request to %s", r.URL)
	return nil, fmt.Errorf("no requests in this test")
}

// open checks the settings only; the first poll finds out if they work.
func TestOpenMakesNoRequest(t *testing.T) {
	old := http.DefaultTransport
	http.DefaultTransport = failTransport{t}
	t.Cleanup(func() { http.DefaultTransport = old })
	setEnv(t, "example.atlassian.net", testEmail, testToken, "", testSecret)
	if _, err := open(parse(t, "jira:projects=OPS,listen=:8789"), source.Env{}); err != nil {
		t.Fatal(err)
	}
}

func TestRegistered(t *testing.T) {
	k, ok := source.Lookup("jira")
	if !ok {
		t.Fatal("jira isn't registered")
	}
	if k.Reads != source.Metrics || k.Mapping != nil {
		t.Errorf("kind = %+v", k)
	}
	if name, _ := source.MappingFor(parse(t, "jira:example.atlassian.net,projects=OPS")); name != "jira" {
		t.Errorf("mapping = %q", name)
	}
}

// With listen=, polls fetch only levels, so a long interval loses nothing.
func TestOpenLongIntervalWithListen(t *testing.T) {
	setEnv(t, "", testEmail, testToken, "", testSecret)
	s, err := openJira(t, "jira:example.atlassian.net,projects=OPS,interval=2h,listen=:8789", source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Interval != 2*time.Hour {
		t.Errorf("interval = %v", s.Interval)
	}
}
