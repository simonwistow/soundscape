package fastly

import (
	"testing"

	"github.com/simonwistow/soundscape/internal/source"
)

// --token no longer defaults to FASTLY_API_TOKEN, so fastly reads it.
func TestOpenFallsBackToEnvToken(t *testing.T) {
	t.Setenv("FASTLY_API_TOKEN", "from-env")
	sp := source.Spec{Kind: "fastly", Options: map[string]string{"service": "SID"}}
	for _, tc := range []struct{ flag, want string }{
		{"", "from-env"},
		{"from-flag", "from-flag"},
	} {
		got, err := open(sp, source.Env{Token: tc.flag})
		if err != nil {
			t.Fatalf("open(token %q): %v", tc.flag, err)
		}
		if tok := got.(Source).Client.Token; tok != tc.want {
			t.Errorf("open(token %q) token = %q, want %q", tc.flag, tok, tc.want)
		}
	}
}
