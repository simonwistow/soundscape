package sentry

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/source"
)

func TestOpen(t *testing.T) {
	for _, tc := range []struct {
		name     string
		spec     string
		env      map[string]string
		token    string
		wantErr  string
		org      string
		tok      string
		projects []string
		envs     []string
		url      string
		interval time.Duration
		listen   string
	}{
		{name: "org from target", spec: "sentry:myorg", token: "t", org: "myorg", tok: "t", url: "https://de.sentry.io", interval: 30 * time.Second},
		{name: "org from SENTRY_ORG", spec: "sentry", env: map[string]string{"SENTRY_ORG": "envorg"}, token: "t", org: "envorg", tok: "t", url: "https://de.sentry.io", interval: 30 * time.Second},
		{name: "target beats SENTRY_ORG", spec: "sentry:myorg", env: map[string]string{"SENTRY_ORG": "envorg"}, token: "t", org: "myorg", tok: "t", url: "https://de.sentry.io", interval: 30 * time.Second},
		{name: "no org", spec: "sentry", token: "t", wantErr: "needs an organisation"},
		{name: "token from SENTRY_AUTH_TOKEN", spec: "sentry:o", env: map[string]string{"SENTRY_AUTH_TOKEN": "st"}, org: "o", tok: "st", url: "https://de.sentry.io", interval: 30 * time.Second},
		{name: "--token beats SENTRY_AUTH_TOKEN", spec: "sentry:o", env: map[string]string{"SENTRY_AUTH_TOKEN": "st"}, token: "flag", org: "o", tok: "flag", url: "https://de.sentry.io", interval: 30 * time.Second},
		{name: "no token", spec: "sentry:o", wantErr: "SENTRY_AUTH_TOKEN"},
		{name: "FASTLY_API_TOKEN is never used", spec: "sentry:o", env: map[string]string{"FASTLY_API_TOKEN": "fastly"}, wantErr: "SENTRY_AUTH_TOKEN"},
		{name: "projects and environments split on +", spec: "sentry:o,project=web + 42,environment=production+staging", token: "t", org: "o", tok: "t", projects: []string{"web", "42"}, envs: []string{"production", "staging"}, url: "https://de.sentry.io", interval: 30 * time.Second},
		{name: "interval", spec: "sentry:o,interval=1m", token: "t", org: "o", tok: "t", url: "https://de.sentry.io", interval: time.Minute},
		{name: "bad interval", spec: "sentry:o,interval=often", token: "t", wantErr: "interval"},
		{name: "interval under 10s", spec: "sentry:o,interval=5s", token: "t", wantErr: "interval"},
		{name: "url", spec: "sentry:o,url=https://sentry.io/", token: "t", org: "o", tok: "t", url: "https://sentry.io", interval: 30 * time.Second},
		{name: "relative url", spec: "sentry:o,url=de.sentry.io", token: "t", wantErr: "url"},
		{name: "non-http url", spec: "sentry:o,url=ftp://de.sentry.io", token: "t", wantErr: "url"},
		{name: "listen without secret", spec: "sentry:o,listen=:8787", token: "t", wantErr: "SENTRY_CLIENT_SECRET"},
		{name: "listen with secret", spec: "sentry:o,listen=:8787", env: map[string]string{"SENTRY_CLIENT_SECRET": "shh"}, token: "t", org: "o", tok: "t", url: "https://de.sentry.io", interval: 30 * time.Second, listen: ":8787"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{"SENTRY_ORG", "SENTRY_AUTH_TOKEN", "FASTLY_API_TOKEN", "SENTRY_CLIENT_SECRET"} {
				t.Setenv(k, tc.env[k])
			}
			sp, err := source.ParseSpec(tc.spec)
			if err != nil {
				t.Fatal(err)
			}
			got, err := open(sp, source.Env{Token: tc.token})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("open(%s) error = %v, want one mentioning %q", tc.spec, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("open(%s): %v", tc.spec, err)
			}
			s := got.(*Source)
			if s.Org != tc.org || s.Token != tc.tok || s.BaseURL != tc.url || s.Interval != tc.interval || s.Listen != tc.listen {
				t.Errorf("open(%s) = org %q token %q url %q interval %v listen %q, want %q %q %q %v %q",
					tc.spec, s.Org, s.Token, s.BaseURL, s.Interval, s.Listen, tc.org, tc.tok, tc.url, tc.interval, tc.listen)
			}
			if !slices.Equal(s.Projects, tc.projects) || !slices.Equal(s.Environments, tc.envs) {
				t.Errorf("open(%s) = projects %q environments %q, want %q %q", tc.spec, s.Projects, s.Environments, tc.projects, tc.envs)
			}
			if tc.listen != "" && s.secret != "shh" {
				t.Errorf("open(%s) secret not taken from SENTRY_CLIENT_SECRET", tc.spec)
			}
			if strings.Contains(sp.String(), "shh") {
				t.Errorf("Spec.String() = %q, holds the secret", sp.String())
			}
		})
	}
}
