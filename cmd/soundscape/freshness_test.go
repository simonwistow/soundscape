package main

import (
	"context"
	"io"
	"log"
	"math"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/theme"
)

// fakePoller is a polled source the test drives: each value sent on ages
// is one tick, that long after its last good poll.
type fakePoller struct {
	ages   chan float64
	events source.EmitEvent
	ready  chan struct{}
}

func (f *fakePoller) Run(ctx context.Context, emit source.Emit) error {
	close(f.ready)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case age := <-f.ages:
			emit(0, map[string]float64{"stale_s": age, "down": 0})
		}
	}
}

func (f *fakePoller) Events(e source.EmitEvent)   { f.events = e }
func (f *fakePoller) PollInterval() time.Duration { return 30 * time.Second }
func (f *fakePoller) PollAge(m map[string]float64) (time.Duration, bool) {
	return time.Duration(m["stale_s"] * float64(time.Second)), true
}

// gainRecorder keeps the bed's last velocity and muffle.
type gainRecorder struct {
	mu           sync.Mutex
	gain, muffle float64
	samples      int
}

func (g *gainRecorder) Send(e event.Event) error {
	if s, ok := e.(event.Sample); ok && s.Actor == "bed" {
		g.mu.Lock()
		g.gain, g.muffle = s.Velocity, s.Muffle
		g.samples++
		g.mu.Unlock()
	}
	return nil
}

func (g *gainRecorder) Close() error { return nil }

const freshMapping = `inputs:
  threat:
    metrics: [a.down, b.down]
    combine: max
  fresh:
    metrics: [a.fresh, b.fresh]
    combine: mean
`

const freshTheme = `name: fresh-test
mood:
  threat: threat
  threshold: 0.5
  confirm: 15
  hold: 60
  settle: 180
  crossfade: 8
  fresh: fresh
  fade: 4
sounds:
  - name: bed
    type: continuous
    output: sample_loop
    input: mood_calm
    muffle: mood_thin
    sample_group: samples/bed
    min_value: 0
    max_value: 1
`

// Two polled sources run together; one stops polling, then the other,
// then both come back. The music thins, goes, and fades back in, and a
// stale source's events don't play.
func TestFreshnessEndToEnd(t *testing.T) {
	prev := log.Writer()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(prev) })

	named := []source.Named{
		{Name: "a", Spec: source.Spec{Kind: "fakepoll", Target: "a"}},
		{Name: "b", Spec: source.Spec{Kind: "fakepoll", Target: "b"}},
	}
	pollers := map[string]*fakePoller{}
	src, err := watchSources(named, func(sp source.Spec) (source.Source, []string, error) {
		f := &fakePoller{ages: make(chan float64), ready: make(chan struct{})}
		pollers[sp.Target] = f
		return f, []string{"created"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m, err := mapping.Load(fstest.MapFS{"m.yaml": {Data: []byte(freshMapping)}}, "m.yaml")
	if err != nil {
		t.Fatal(err)
	}
	th, err := theme.Load(fstest.MapFS{"t.yaml": {Data: []byte(freshTheme)}}, "t.yaml")
	if err != nil {
		t.Fatal(err)
	}
	out := &gainRecorder{}
	engine := theme.NewEngineWithSeed(th, out, 1)
	conditioner := mapping.NewConditioner(m)

	var events []source.Event
	var evMu sync.Mutex
	src.(source.EventSource).Events(func(ev source.Event) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})

	// Merge only once both sources have ticked, however slow the machine:
	// its usual two-second wait would add merged ticks of its own.
	src.(*source.Merged).Wait = time.Hour

	// The first merged tick can hold one source alone, since the other
	// hasn't started yet, which leaves one round with a merged tick more
	// than the test reads. So the merged ticks are buffered, and the merge
	// never waits for the test.
	processed := make(chan struct{}, 128)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = src.Run(ctx, func(ts int64, raw map[string]float64) {
			engine.Process(ts, conditioner.Apply(raw))
			select {
			case processed <- struct{}{}:
			case <-ctx.Done():
			}
		})
	}()
	a, b := pollers["a"], pollers["b"]
	// wait fails the test rather than hang it, if a step never happens.
	wait := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	send := func(name string, f *fakePoller, age float64) {
		t.Helper()
		select {
		case f.ages <- age:
		case <-time.After(10 * time.Second):
			t.Fatalf("timed out sending %s a tick", name)
		}
	}
	wait("a to start", a.ready)
	wait("b to start", b.ready)

	// round sends one tick from each source and waits for the merged tick.
	round := func(ageA, ageB float64) (gain, muffle float64) {
		t.Helper()
		send("a", a, ageA)
		send("b", b, ageB)
		wait("the merged tick", processed)
		out.mu.Lock()
		defer out.mu.Unlock()
		return out.gain, out.muffle
	}
	rounds := func(n int, ageA, ageB float64) (gain, muffle float64) {
		for range n {
			gain, muffle = round(ageA, ageB)
		}
		return gain, muffle
	}

	if g, mu := rounds(20, 5, 5); g != 1 || mu != 0 {
		t.Fatalf("both fresh: gain %v, muffle %v; want 1 and 0", g, mu)
	}
	a.events(source.Event{Metric: "created", At: time.Now()})

	// b stops polling: 91s is past three of its 30s intervals.
	g, mu := rounds(10, 5, 91)
	if math.Abs(g-0.5) > 1e-9 || math.Abs(mu-1) > 0.01 {
		t.Fatalf("b stale: gain %v, muffle %v; want 0.5 and nearly 1", g, mu)
	}
	b.events(source.Event{Metric: "created", At: time.Now()})

	// Then a too.
	if g, _ := rounds(10, 200, 200); g != 0 {
		t.Fatalf("both stale: gain %v, want 0", g)
	}

	// Both come back, and the music fades in over 4 seconds.
	g, _ = rounds(2, 1, 1)
	if g <= 0 || g >= 1 {
		t.Errorf("2s after coming back: gain %v, want on its way up", g)
	}
	if g, mu := rounds(4, 1, 1); g != 1 || mu != 0 {
		t.Errorf("back: gain %v, muffle %v; want 1 and 0", g, mu)
	}

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) != 1 || !strings.HasPrefix(events[0].Metric, "a.") {
		t.Errorf("events passed on: %v; want only a's, sent while it was fresh", events)
	}
}

// The simulation doesn't poll, so it never goes stale: its ticks carry
// no fresh metric, and a mapping's fresh input stays unbound.
func TestSimulateIsNeverStale(t *testing.T) {
	src, err := openSources([]source.Named{{Name: "simulate", Spec: source.Spec{Kind: "simulate"}}}, source.Env{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := src.(source.Polled); ok {
		t.Fatal("simulate is a source.Polled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := make(chan map[string]float64, 1)
	go func() {
		_ = src.Run(ctx, func(_ int64, m map[string]float64) {
			select {
			case got <- m:
			default:
			}
		})
	}()
	select {
	case m := <-got:
		if _, ok := m[source.FreshMetric]; ok {
			t.Errorf("a simulate tick has %s: %v", source.FreshMetric, m)
		}
	case <-ctx.Done():
		t.Fatal("no tick from simulate")
	}
}
