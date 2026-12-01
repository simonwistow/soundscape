package wikipedia

import (
	"strings"

	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/spec"
)

func init() {
	source.Register(source.Kind{
		Kind: spec.Kind{Name: "wikipedia", Options: []string{"wikis"}, Help: "Wikimedia's recent changes; wikis limits it to some, joined with +, e.g. wikis=enwiki+dewiki"},
		Open: func(s source.Spec, env source.Env) (source.Source, error) {
			var wikis []string
			for _, w := range strings.Split(s.Options["wikis"], "+") {
				if w = strings.TrimSpace(w); w != "" {
					wikis = append(wikis, w)
				}
			}
			return Source{Wikis: wikis, Verbose: env.Verbose}, nil
		},
	})
}
