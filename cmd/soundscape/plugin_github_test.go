//go:build !nogithub

package main

import (
	"slices"
	"testing"

	"github.com/simonwistow/soundscape/internal/source"
)

func TestGitHubIsRegistered(t *testing.T) {
	if !slices.Contains(source.Kinds(), "github") {
		t.Errorf("--source kinds %q don't include github", source.Kinds())
	}
	for _, v := range []string{"github:acme,repos=api", "github:repos=acme/api"} {
		spec, err := source.ParseSpec(v)
		if err != nil {
			t.Fatal(err)
		}
		if name, err := source.MappingFor(spec); err != nil || name != "github" {
			t.Errorf("MappingFor(%s) = %q, %v; want github", v, name, err)
		}
	}
}
