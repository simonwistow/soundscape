package main

import (
	"reflect"
	"testing"

	"github.com/simonwistow/soundscape/internal/source"
)

func fakeKinds(name string) (source.Kind, bool) {
	switch name {
	case "jira":
		return source.Kind{Events: []string{"issues_created", "issues_commented"}}, true
	case "github":
		return source.Kind{Events: []string{"runs_failed"}}, true
	case "simulate":
		return source.Kind{}, true
	}
	return source.Kind{}, false
}

func TestEventMetricsOfOneSourceAreBare(t *testing.T) {
	got := eventMetrics([]source.Named{{Name: "jira", Spec: source.Spec{Kind: "jira"}}}, fakeKinds)
	if want := []string{"issues_created", "issues_commented"}; !reflect.DeepEqual(got, want) {
		t.Errorf("eventMetrics = %v, want %v", got, want)
	}
}

func TestEventMetricsOfSeveralSourcesArePrefixed(t *testing.T) {
	got := eventMetrics([]source.Named{
		{Name: "tickets", Spec: source.Spec{Kind: "jira"}},
		{Name: "ci", Spec: source.Spec{Kind: "github"}},
		{Name: "sim", Spec: source.Spec{Kind: "simulate"}},
	}, fakeKinds)
	want := []string{"tickets.issues_created", "tickets.issues_commented", "ci.runs_failed"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("eventMetrics = %v, want %v", got, want)
	}
}
