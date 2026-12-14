package fastly

import (
	"fmt"
	"os"

	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	source.Register(source.Kind{
		Kind: spec.Kind{Name: "fastly", Options: []string{"service"}, Help: "Fastly's real-time analytics; service defaults to FASTLY_SERVICE_ID, and the token comes from --token or FASTLY_API_TOKEN"},
		Open: open,
	})
}

func open(s source.Spec, env source.Env) (source.Source, error) {
	service := s.Options["service"]
	if service == "" {
		service = os.Getenv("FASTLY_SERVICE_ID")
	}
	tok := env.Token
	if tok == "" {
		tok = os.Getenv("FASTLY_API_TOKEN")
	}
	if service == "" || tok == "" {
		return nil, fmt.Errorf("the fastly source needs a service (fastly:service=SID or FASTLY_SERVICE_ID) and a token (--token or FASTLY_API_TOKEN)")
	}
	return Source{Client: NewClient(tok, service), Verbose: env.Verbose}, nil
}
