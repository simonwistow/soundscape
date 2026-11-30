package output

import (
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
)

type observer struct{ got []map[string]float64 }

func (o *observer) Send(event.Event) error { return nil }
func (o *observer) OnInputs(_ time.Time, in map[string]float64) {
	o.got = append(o.got, in)
}

func TestMultiPassesInputsToObserversOnly(t *testing.T) {
	a, b := &observer{}, &observer{}
	m := NewMulti(a, Discard{}, b)
	m.OnInputs(time.Unix(1, 0), map[string]float64{"trouble": 0.5})
	if len(a.got) != 1 || len(b.got) != 1 {
		t.Fatalf("observers saw %d and %d ticks, want 1 each", len(a.got), len(b.got))
	}
	a.got[0]["trouble"] = 1
	if b.got[0]["trouble"] != 0.5 {
		t.Errorf("observers share a map: b sees trouble=%v", b.got[0]["trouble"])
	}
}
