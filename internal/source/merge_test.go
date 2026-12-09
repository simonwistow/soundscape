package source

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"
)

// fakePart is a source the test drives: each tick it's given is emitted
// before tick returns, and finish makes Run return.
type fakePart struct {
	ticks     chan map[string]float64
	acks      chan struct{}
	finish    chan error
	cancelled chan struct{}
}

func newFakePart() *fakePart {
	return &fakePart{
		ticks:     make(chan map[string]float64),
		acks:      make(chan struct{}),
		finish:    make(chan error),
		cancelled: make(chan struct{}),
	}
}

func (p *fakePart) Run(ctx context.Context, emit Emit) error {
	for {
		select {
		case m := <-p.ticks:
			emit(0, m)
			p.acks <- struct{}{}
		case err := <-p.finish:
			return err
		case <-ctx.Done():
			close(p.cancelled)
			return ctx.Err()
		}
	}
}

// tick emits m, and returns once the merge has it.
func (p *fakePart) tick(t *testing.T, m map[string]float64) {
	t.Helper()
	select {
	case p.ticks <- m:
	case <-time.After(2 * time.Second):
		t.Fatal("the part isn't running")
	}
	select {
	case <-p.acks:
	case <-time.After(2 * time.Second):
		t.Fatal("the merge didn't take the tick")
	}
}

type mergeTick struct {
	ts      int64
	metrics map[string]float64
}

// startMerge runs parts merged, with wait, at a fixed time. Its ticks go
// to the channel, and Run's result to the other.
func startMerge(t *testing.T, ctx context.Context, wait time.Duration, parts ...Part) (<-chan mergeTick, <-chan error) {
	t.Helper()
	m := Merge(parts)
	m.Wait = wait
	m.Now = func() time.Time { return time.Unix(1000, 0) }
	ticks := make(chan mergeTick, 100)
	done := make(chan error, 1)
	go func() {
		done <- m.Run(ctx, func(ts int64, metrics map[string]float64) {
			ticks <- mergeTick{ts, maps.Clone(metrics)}
		})
	}()
	return ticks, done
}

func next(t *testing.T, ticks <-chan mergeTick) mergeTick {
	t.Helper()
	select {
	case tk := <-ticks:
		return tk
	case <-time.After(2 * time.Second):
		t.Fatal("no merged tick")
		return mergeTick{}
	}
}

func none(t *testing.T, ticks <-chan mergeTick) {
	t.Helper()
	select {
	case tk := <-ticks:
		t.Fatalf("unexpected merged tick %+v", tk)
	case <-time.After(50 * time.Millisecond):
	}
}

func wantMetrics(t *testing.T, got mergeTick, want map[string]float64) {
	t.Helper()
	if !maps.Equal(got.metrics, want) {
		t.Errorf("merged tick = %v, want %v", got.metrics, want)
	}
}

const forever = time.Hour

func TestMergePrefixesMetrics(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	ticks, _ := startMerge(t, t.Context(), forever, Part{"a", a}, Part{"b", b})
	a.tick(t, map[string]float64{"x": 1})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.x": 1})
	b.tick(t, map[string]float64{"x": 2})
	a.tick(t, map[string]float64{"y": 3})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.y": 3, "b.x": 2})
}

func TestMergeWaitsForEveryPart(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	ticks, _ := startMerge(t, t.Context(), forever, Part{"a", a}, Part{"b", b})
	a.tick(t, map[string]float64{"x": 1})
	next(t, ticks)
	b.tick(t, map[string]float64{"x": 2})
	none(t, ticks)
	a.tick(t, map[string]float64{"x": 3})
	next(t, ticks)

	a.tick(t, map[string]float64{"x": 5})
	none(t, ticks)
	b.tick(t, map[string]float64{"x": 6})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.x": 5, "b.x": 6})
}

// A rate missing from a tick is 0 there, as sentry leaves out zero rates.
func TestMergeAveragesRepeatTicks(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	ticks, _ := startMerge(t, t.Context(), forever, Part{"a", a}, Part{"b", b})
	a.tick(t, map[string]float64{})
	next(t, ticks)
	b.tick(t, map[string]float64{})
	a.tick(t, map[string]float64{})
	next(t, ticks)

	a.tick(t, map[string]float64{"r": 2})
	a.tick(t, map[string]float64{})
	b.tick(t, map[string]float64{"s": 1})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.r": 1, "b.s": 1})
}

func TestMergeHoldsAPartThatMissesARound(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	ticks, _ := startMerge(t, t.Context(), 30*time.Millisecond, Part{"a", a}, Part{"b", b})
	a.tick(t, map[string]float64{"x": 1})
	next(t, ticks)
	b.tick(t, map[string]float64{"x": 2})
	a.tick(t, map[string]float64{"x": 3})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.x": 3, "b.x": 2})

	a.tick(t, map[string]float64{"x": 4})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.x": 4, "b.x": 2})
}

func TestMergeLeavesOutAPartNotYetStarted(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	ticks, _ := startMerge(t, t.Context(), forever, Part{"a", a}, Part{"b", b})
	a.tick(t, map[string]float64{"x": 1})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.x": 1})
	a.tick(t, map[string]float64{"x": 2})
	wantMetrics(t, next(t, ticks), map[string]float64{"a.x": 2})
}

func TestMergeTimestampsAlwaysRise(t *testing.T) {
	a := newFakePart()
	ticks, _ := startMerge(t, t.Context(), forever, Part{"a", a})
	var last int64
	for i := range 3 {
		a.tick(t, map[string]float64{"x": 1})
		tk := next(t, ticks)
		if i == 0 && tk.ts != 1000 {
			t.Errorf("first merged tick at %d, want now (1000)", tk.ts)
		}
		if tk.ts <= last {
			t.Errorf("merged tick %d at %d, after %d", i, tk.ts, last)
		}
		last = tk.ts
	}
}

func TestMergeReturnsAPartsError(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	_, done := startMerge(t, t.Context(), forever, Part{"a", a}, Part{"b", b})
	select {
	case b.finish <- errors.New("boom"):
	case <-time.After(2 * time.Second):
		t.Fatal("the part isn't running")
	}
	select {
	case err := <-done:
		if err == nil || err.Error() != "b: boom" {
			t.Errorf("Run = %v, want b: boom", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run didn't return")
	}
	select {
	case <-a.cancelled:
	default:
		t.Error("the other part wasn't cancelled")
	}
}

// A recording that ends ends the run.
func TestMergeEndsWhenAPartEnds(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	_, done := startMerge(t, t.Context(), forever, Part{"a", a}, Part{"b", b})
	select {
	case a.finish <- nil:
	case <-time.After(2 * time.Second):
		t.Fatal("the part isn't running")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run = %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run didn't return")
	}
	select {
	case <-b.cancelled:
	default:
		t.Error("the other part wasn't cancelled")
	}
}

func TestMergeStopsOnCancel(t *testing.T) {
	a, b := newFakePart(), newFakePart()
	ctx, cancel := context.WithCancel(t.Context())
	_, done := startMerge(t, ctx, forever, Part{"a", a}, Part{"b", b})
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run didn't return")
	}
	for _, p := range []*fakePart{a, b} {
		select {
		case <-p.cancelled:
		case <-time.After(2 * time.Second):
			t.Fatal("a part wasn't cancelled")
		}
	}
}
