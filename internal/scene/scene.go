// Package scene draws the soundscape as a forest in a web browser: the
// trees sway with the wind, the river rises and dries up, birds come and
// go and the weather turns, all following the theme's inputs, while
// thunder, splashes, woodpeckers and birdsong show in the picture as they
// sound.
//
// It comes in three styles, each a page of its own: pixel art, a sumi-e
// ink-wash painting, and a flat-shaded low-poly valley drawn with WebGL2.
// It serves them, and a stream of Server-Sent Events to whichever is
// open:
//
//	event: scene
//	data: {"t":1765550000000,"dials":{"wind":0.3,"water":0.6,"birds":0.4,"weather":0.1},"inputs":{...}}
//
//	event: sound
//	data: {"sound":"thunder","group":"thunder","gain":0.8,"pan":-0.2,"pitch":0.9}
//
// A scene message comes with every tick: the scene's four dials, each
// taken from the input it's bound to, and every input besides, for the
// page to show. A sound message comes with every one-shot sample or note;
// loops and controls are left out, since the inputs already carry them.
//
// Server-Sent Events rather than a WebSocket: the stream only goes one
// way, the standard library has all of it, and a browser reconnects by
// itself when soundscape restarts.
package scene

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"math"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/event"
	"github.com/simonwistow/soundscape/internal/output"
)

//go:embed pixel.html
var pixelPage []byte

//go:embed ink.html
var inkPage []byte

//go:embed lowpoly.html
var lowpolyPage []byte

// Styles are the pages the scene can be drawn as, by name. Each is served
// at /NAME, and the output's own style at / as well.
var Styles = map[string][]byte{"pixel": pixelPage, "ink": inkPage, "lowpoly": lowpolyPage}

// DefaultStyle is the style without a style option.
const DefaultStyle = "pixel"

// Style returns the style options ask for (style=ink), or the default.
func Style(options map[string]string) (string, error) {
	s, ok := options["style"]
	if !ok {
		return DefaultStyle, nil
	}
	if _, ok := Styles[s]; !ok {
		return "", fmt.Errorf("style=%s: want one of %s", s, strings.Join(StyleNames(), ", "))
	}
	return s, nil
}

// StyleNames returns the styles' names, sorted.
func StyleNames() []string {
	return slices.Sorted(maps.Keys(Styles))
}

// DefaultAddr is where a scene is served without a target.
const DefaultAddr = "localhost:8642"

// Dials are the scene's controls, in the order the page shows them.
var Dials = []string{"wind", "water", "birds", "weather"}

// defaults lists the inputs each dial follows when no option names one:
// the first that the theme and mapping have. The forest's storm is its
// weather, and storms are windy.
var defaults = map[string][]string{
	"wind":    {"storm", "trouble"},
	"water":   {"flow"},
	"birds":   {"activity"},
	"weather": {"storm", "trouble"},
}

// Bind works out which input each dial follows, from options such as
// wind=quirks and otherwise the defaults. A dial with nothing to follow is
// left out, and the page's slider drives it. An option naming an input
// that isn't there is an error.
func Bind(options map[string]string, inputs []string) (map[string]string, error) {
	binds, missing := resolve(options, inputs)
	if len(missing) > 0 {
		d := missing[0]
		return nil, fmt.Errorf("%s=%s: the theme and mapping have no input %q (they have %s)",
			d, options[d], options[d], strings.Join(inputs, ", "))
	}
	return binds, nil
}

// resolve binds what it can, and returns the dials whose options name an
// input that isn't there.
func resolve(options map[string]string, inputs []string) (binds map[string]string, missing []string) {
	binds = make(map[string]string)
	for _, d := range Dials {
		if in, ok := options[d]; ok {
			if slices.Contains(inputs, in) {
				binds[d] = in
			} else {
				missing = append(missing, d)
			}
			continue
		}
		for _, in := range defaults[d] {
			if slices.Contains(inputs, in) {
				binds[d] = in
				break
			}
		}
	}
	return binds, missing
}

// Output serves the scene and streams the theme to every page that's
// open on it.
type Output struct {
	options map[string]string
	style   string
	srv     *http.Server
	url     string

	mu      sync.Mutex
	binds   map[string]string
	clients map[chan []byte]struct{}
	last    []byte // the latest scene message, for a page that opens between ticks
	closed  bool
}

// Listen starts serving the scene on addr ("host:port"; port 0 picks
// one), in the style options say, its dials bound as options say to
// names' inputs.
func Listen(addr string, options map[string]string, names output.Names) (*Output, error) {
	style, err := Style(options)
	if err != nil {
		return nil, err
	}
	binds, err := Bind(options, names.Inputs)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("scene: %w", err)
	}
	o := &Output{
		options: options,
		style:   style,
		binds:   binds,
		clients: make(map[chan []byte]struct{}),
		url:     pageURL(ln.Addr()),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) { servePage(w, Styles[o.style]) })
	mux.HandleFunc("GET /{style}", func(w http.ResponseWriter, r *http.Request) {
		page, ok := Styles[r.PathValue("style")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		servePage(w, page)
	})
	mux.HandleFunc("GET /events", o.serveEvents)
	o.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := o.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Printf("scene: %v", err)
		}
	}()
	return o, nil
}

// pageURL is the address to open the page at: a server listening on
// every interface is still reached on this machine as localhost.
func pageURL(a net.Addr) string {
	host, port, err := net.SplitHostPort(a.String())
	if err != nil {
		return "http://" + a.String() + "/"
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "localhost"
	}
	return "http://" + net.JoinHostPort(host, port) + "/"
}

// URL is where the page is, in the output's style. Every style is also
// at URL + its name.
func (o *Output) URL() string { return o.url }

// StyleName is the style the output's page is drawn in.
func (o *Output) StyleName() string { return o.style }

// Binds returns which input each dial follows.
func (o *Output) Binds() map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return maps.Clone(o.binds)
}

// servePage serves a page, telling it where its stream is.
func servePage(w http.ResponseWriter, page []byte) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(bytes.Replace(page, []byte(`data-stream=""`), []byte(`data-stream="/events"`), 1))
}

// serveEvents streams messages to one page until it goes away or the
// output closes.
func (o *Output) serveEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ch := make(chan []byte, 64)
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		http.Error(w, "soundscape is stopping", http.StatusServiceUnavailable)
		return
	}
	o.clients[ch] = struct{}{}
	last := o.last
	o.mu.Unlock()
	defer o.drop(ch)

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	// Ask a page that loses us to try again after two seconds.
	_, _ = fmt.Fprint(w, "retry: 2000\n\n")
	if last != nil {
		_, _ = w.Write(last)
	}
	flusher.Flush()

	// A comment now and then keeps a quiet stream from being cut off.
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if _, err := w.Write(msg); err != nil {
				return
			}
			flusher.Flush()
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (o *Output) drop(ch chan []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.clients[ch]; ok {
		delete(o.clients, ch)
		close(ch)
	}
}

// broadcast sends msg to every page. A page that's fallen behind misses
// it rather than holding the engine up: the next tick's scene supersedes
// it anyway.
func (o *Output) broadcast(msg []byte, scene bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.closed {
		return
	}
	if scene {
		o.last = msg
	}
	for ch := range o.clients {
		select {
		case ch <- msg:
		default:
		}
	}
}

// message formats one Server-Sent Event.
func message(name string, v any) ([]byte, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", name, data), nil
}

type sceneMsg struct {
	T      int64              `json:"t"`
	Dials  map[string]float64 `json:"dials"`
	Inputs map[string]float64 `json:"inputs"`
}

type soundMsg struct {
	Sound string  `json:"sound"`
	Group string  `json:"group,omitempty"`
	Gain  float64 `json:"gain"`
	Pan   float64 `json:"pan"`
	Pitch float64 `json:"pitch,omitempty"`
}

// OnInputs sends the tick's dials and inputs to every page.
func (o *Output) OnInputs(t time.Time, in map[string]float64) {
	o.mu.Lock()
	binds := o.binds
	o.mu.Unlock()

	m := sceneMsg{T: t.UnixMilli(), Dials: make(map[string]float64), Inputs: make(map[string]float64)}
	for k, v := range in {
		if finite(v) {
			m.Inputs[k] = v
		}
	}
	for d, name := range binds {
		if v, ok := m.Inputs[name]; ok {
			m.Dials[d] = min(1, max(0, v))
		}
	}
	msg, err := message("scene", m)
	if err != nil {
		log.Printf("scene: %v", err)
		return
	}
	o.broadcast(msg, true)
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Send passes each one-shot sound on to the pages, to show as it plays.
func (o *Output) Send(e event.Event) error {
	var m soundMsg
	switch ev := e.(type) {
	case event.Sample:
		if ev.Loop {
			return nil
		}
		m = soundMsg{Sound: ev.Actor, Group: filepath.Base(ev.Group), Gain: ev.Velocity, Pan: ev.Pan, Pitch: ev.Pitch}
	case event.Note:
		m = soundMsg{Sound: ev.Actor, Gain: float64(ev.Velocity) / 127}
	default:
		return nil
	}
	if !finite(m.Gain) || !finite(m.Pan) || !finite(m.Pitch) {
		return nil
	}
	msg, err := message("sound", m)
	if err != nil {
		return err
	}
	o.broadcast(msg, false)
	return nil
}

// Rebind follows a hot reload of the theme or mapping. A dial whose
// option names an input that's gone is left to its slider until it's
// back.
func (o *Output) Rebind(names output.Names) {
	binds, missing := resolve(o.options, names.Inputs)
	for _, d := range missing {
		log.Printf("scene: %s=%s: the theme and mapping have no input %q now; the page's slider drives %s", d, o.options[d], o.options[d], d)
	}
	o.mu.Lock()
	o.binds = binds
	o.mu.Unlock()
}

// Close ends every page's stream and stops serving.
func (o *Output) Close() error {
	o.mu.Lock()
	o.closed = true
	for ch := range o.clients {
		delete(o.clients, ch)
		close(ch)
	}
	o.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return o.srv.Shutdown(ctx)
}
