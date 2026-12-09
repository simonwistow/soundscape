package mapping

import (
	"reflect"
	"testing"
)

func eventMapping() Mapping {
	return Mapping{Inputs: map[string]Input{
		"tickets_new": {Metric: "jira.issues_created"},
		"outages":     {Metrics: []string{"sentry.uptime_failures", "betterstack.incidents_started"}, Combine: "max"},
		"alarms":      {Metrics: []string{"betterstack.incidents_started", "github.runs_failed"}, Combine: "sum"},
		"activity":    {Metric: "sentry.transactions"},
		"queried":     {Query: "up"},
	}}
}

func TestRouteFindsEveryInputAMetricFeeds(t *testing.T) {
	c := NewConditioner(eventMapping())
	for metric, want := range map[string][]string{
		"jira.issues_created":           {"tickets_new"},
		"betterstack.incidents_started": {"alarms", "outages"},
		"sentry.uptime_failures":        {"outages"},
		"sentry.errors":                 nil,
	} {
		if got := c.Route(metric); !reflect.DeepEqual(got, want) {
			t.Errorf("Route(%s) = %v, want %v", metric, got, want)
		}
	}
}

func TestRouteFollowsAReload(t *testing.T) {
	c := NewConditioner(eventMapping())
	c.Reload(Mapping{Inputs: map[string]Input{"bells": {Metric: "jira.issues_created"}}})
	if got := c.Route("jira.issues_created"); !reflect.DeepEqual(got, []string{"bells"}) {
		t.Errorf("Route after a reload = %v, want [bells]", got)
	}
}

func TestEventInputsAreThoseReadingAnEventMetric(t *testing.T) {
	got := EventInputs(eventMapping(), []string{"jira.issues_created", "github.runs_failed"})
	if want := []string{"alarms", "tickets_new"}; !reflect.DeepEqual(got, want) {
		t.Errorf("EventInputs = %v, want %v", got, want)
	}
	if got := EventInputs(eventMapping(), nil); len(got) != 0 {
		t.Errorf("EventInputs with no event metrics = %v, want none", got)
	}
}
