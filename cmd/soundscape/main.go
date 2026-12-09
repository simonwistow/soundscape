package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/audio"
	"github.com/simonwistow/soundscape/internal/cli"
	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/render"
	"github.com/simonwistow/soundscape/internal/sampler"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/synth"
	"github.com/simonwistow/soundscape/internal/theme"
)

const sampleRate = 44100

func main() {
	var (
		mappingsFlag = flag.String("mappings", "", "mapping from the source's metrics to the theme's inputs: a name (mappings/NAME.yaml if there is one, else the built-in one) or a path (default: the one named after the source, e.g. wikipedia for --source wikipedia:wikis=enwiki; several sources need one)")
		token        = flag.String("token", "", "API token for the source; each source falls back to its own variable, e.g. FASTLY_API_TOKEN or SENTRY_AUTH_TOKEN. Not for several sources")

		themeFlag = flag.String("theme", "forest", "the theme: a name (themes/NAME/ if there is one, else the built-in one; see soundscape themes) or a path to a theme.yaml or its directory")
		soundFont = flag.String("soundfont", "", "optional SF2 SoundFont, to play note and cc sounds through the speakers and into recordings")
		verbose   = flag.Bool("verbose", false, "log telemetry")
		seed      = flag.Int64("seed", 0, "random seed for probabilistic events (0 = random each run)")
		watch     = flag.Bool("watch", true, "reload the theme and mapping files automatically when they change")
		duration  = flag.Duration("duration", 0, "stop after this much soundscape (e.g. 10m; 0 = run until stopped, or a recording ends). With a source that can be replayed (simulate, file) and only offline outputs (file, midi-file, console), it renders as fast as it can instead of in real time")
	)
	var sources, outputs stringList
	flag.Var(&sources, "source", "where the telemetry comes from (default "+defaultSourceHelp()+"); repeat for several, whose metrics the mapping reads as NAME.metric:"+source.Help())
	flag.Var(&outputs, "output", "where the soundscape goes; repeat for several:"+output.Help())
	flag.Usage = usage

	// The run's flags are defined first, for soundscape help to list.
	if cli.Is(os.Args[1:]) {
		os.Exit(cli.Run(os.Args[1:], os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		os.Exit(cli.Run([]string{"version"}, os.Stderr))
	}
	if err := checkRemovedFlags(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	flag.Parse()
	if flag.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "soundscape: no command %q (see soundscape help)\n", flag.Arg(0))
		os.Exit(2)
	}

	specs, err := output.ParseSpecs(outputs)
	if err != nil {
		log.Fatal(err)
	}

	named, mappingFile, err := pickSources(sources, *mappingsFlag)
	if err != nil {
		log.Fatal(err)
	}
	if err := checkToken(*token, len(named)); err != nil {
		log.Fatal(err)
	}
	m, err := loadMapping(mappingFile, named)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("%s, mapping: %s", describeSources(named), mappingFile)

	src, err := openSources(named, source.Env{Queries: m.Queries(), Token: *token, Verbose: *verbose})
	if err != nil {
		log.Fatal(err)
	}

	themeFile, err := assets.Theme(*themeFlag)
	if err != nil {
		log.Fatal(err)
	}
	th, err := theme.Load(themeFile.FS, themeFile.Path)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("theme: %s", themeFile)
	warnUnbound(m, th)

	// Render faster than real time when there's an end (a --duration, or
	// a recording that doesn't loop), the source can be stepped, and
	// nothing has to keep pace with the world. Everything then times
	// itself by a virtual clock that the render moves along.
	stepper, steppable := src.(source.Stepper)
	ender, _ := src.(source.Ender)
	ends := *duration > 0 || (ender != nil && ender.Ends())
	fast := ends && steppable && output.Offline(specs)
	if len(named) > 1 && ends && output.Offline(specs) {
		log.Printf("several sources run in real time; to render faster, record them with --output telemetry:PATH.jsonl and replay that with --source file:PATH.jsonl")
	}
	var clk clock.Clock = clock.Real{}
	var virtual *clock.Virtual
	if fast {
		virtual = clock.NewVirtual(time.Now())
		clk = virtual
	}

	outs, err := buildOutput(th, specs, outputOptions{
		mapping:   m,
		soundFont: *soundFont,
		clock:     clk,
		seed:      *seed,
		start:     !fast,
	})
	if err != nil {
		log.Fatal(err)
	}
	closeOutput := outs.close
	defer closeOutput()

	var engine *theme.Engine
	if *seed != 0 {
		engine = theme.NewEngineWithSeed(th, outs.events, *seed)
	} else {
		engine = theme.NewEngine(th, outs.events)
	}
	engine.UseClock(clk)
	conditioner := mapping.NewConditioner(m)
	process := func(ts int64, raw map[string]float64) {
		outs.tick(ts, raw)
		engine.Process(ts, conditioner.Apply(raw))
	}
	// Events play on the inputs that read their metrics, when they're
	// due, rather than as the rate of the tick that carries them.
	events := eventMetrics(named, source.Lookup)
	if es, ok := src.(source.EventSource); ok {
		engine.SetEventInputs(mapping.EventInputs(m, events))
		es.Events(func(ev source.Event) {
			for _, input := range conditioner.Route(ev.Metric) {
				engine.Trigger(input, ev.Due())
			}
		})
	} else {
		events = nil
	}

	if fast {
		renderFast(stepper, process, virtual, outs.mixer, *duration)
		return
	}

	// A theme run typically loops forever, so make sure Ctrl+C/SIGTERM
	// still finalizes output that needs an explicit close (notably the
	// MIDI file's end-of-track marker) instead of just getting killed.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		log.Println("shutting down...")
		closeOutput()
		os.Exit(0)
	}()

	// Built-in files can't change; a copy on disk can.
	if *watch {
		r := &reloader{
			themeFile: themeFile, mappingFile: mappingFile, sources: named,
			engine: engine, conditioner: conditioner, player: outs.player,
			rebind: outs.rebind, theme: th, mapping: m, events: events,
		}
		if !themeFile.BuiltIn {
			go watchFile(themeFile.Path, r.reloadTheme)
		}
		if !mappingFile.BuiltIn {
			go watchFile(mappingFile.Path, r.reloadMapping)
		}
		for _, w := range outs.watch {
			for _, path := range w.Files() {
				go watchFile(path, func() error { return w.Reload(path) })
			}
		}
	}

	ctx := context.Background()
	if *duration > 0 {
		log.Printf("running for %v, in real time", *duration)
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}
	err = src.Run(ctx, process)
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		log.Fatal(err)
	}
}

// renderFast renders duration of soundscape (0: until the source ends) as
// fast as it can, logging its progress, until it's done or Ctrl+C stops it
// early. The caller then finishes the outputs.
func renderFast(src source.Stepper, process func(int64, map[string]float64), clk *clock.Virtual, mixer *audio.Mixer, duration time.Duration) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	of := ""
	if duration > 0 {
		of = fmt.Sprintf(" of %v", duration)
		log.Printf("rendering %v, faster than real time", duration)
	} else {
		duration = 100 * 365 * 24 * time.Hour // the source will end first
		log.Printf("rendering to the end of the source, faster than real time")
	}
	began := time.Now()
	lastLog := began
	rendered := render.Run(ctx, render.Config{
		Source:     src,
		Process:    process,
		Clock:      clk,
		Mixer:      mixer,
		SampleRate: sampleRate,
		Duration:   duration,
		Progress: func(done time.Duration) {
			if time.Since(lastLog) >= 5*time.Second {
				lastLog = time.Now()
				log.Printf("rendered %v%s", done.Round(time.Second), of)
			}
		},
	})

	took := time.Since(began)
	speed := ""
	if took > 0 {
		speed = fmt.Sprintf(", %.0fx real time", rendered.Seconds()/took.Seconds())
	}
	if ctx.Err() != nil {
		log.Printf("stopped after rendering %v%s", rendered.Round(time.Second), of)
		return
	}
	if took < time.Second {
		took = took.Round(time.Millisecond)
	} else {
		took = took.Round(100 * time.Millisecond)
	}
	log.Printf("rendered %v in %v%s", rendered.Round(time.Second), took, speed)
}

// version is set by release builds with -ldflags "-X main.version=v1.2.3".
var version string

// buildVersion reports which soundscape this is: the release it was built
// as, else the module version `go install ...@v1.2.3` records, else "devel".
func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "devel"
}

// defaultSource is the source without --source: fastly if
// FASTLY_SERVICE_ID is set and this soundscape has it, else simulate.
func defaultSource(serviceID string) string {
	if _, ok := source.Lookup("fastly"); ok && serviceID != "" {
		return "fastly"
	}
	return "simulate"
}

func defaultSourceHelp() string {
	if _, ok := source.Lookup("fastly"); ok {
		return "fastly if FASTLY_SERVICE_ID is set, else simulate"
	}
	return "simulate"
}

// pickSources works out the sources and the mapping file: --source,
// else defaultSource; and --mappings, else the mapping named after the
// source. A recording's metrics could be anyone's, so a file source needs
// --mappings, unless it's an access log or a packet capture, whose
// metrics soundscape names. Several sources need --mappings too, and
// can't include one that runs queries, since their metrics are merged.
func pickSources(values []string, mappingsFlag string) ([]source.Named, assets.File, error) {
	if len(values) == 0 {
		values = []string{defaultSource(os.Getenv("FASTLY_SERVICE_ID"))}
	}
	named, err := source.ParseSpecs(values)
	if err != nil {
		return nil, assets.File{}, err
	}
	if len(named) > 1 {
		for _, n := range named {
			if k, _ := source.Lookup(n.Spec.Kind); k.Reads == source.Queries {
				return nil, assets.File{}, fmt.Errorf("the %s source runs queries, so it can't be run with other sources", n.Spec.Kind)
			}
		}
		if mappingsFlag == "" {
			return nil, assets.File{}, errors.New("with several sources, name the mapping with --mappings, e.g. --mappings mine.yaml")
		}
	}
	if mappingsFlag == "" {
		if mappingsFlag, err = source.MappingFor(named[0].Spec); err != nil {
			return nil, assets.File{}, err
		}
	}
	f, err := assets.Mapping(mappingsFlag)
	return named, f, err
}

// eventMetrics returns the metrics the sources report as events, named
// as the mapping reads them: prefixed with their source's name when
// there are several.
func eventMetrics(named []source.Named, lookup func(string) (source.Kind, bool)) []string {
	var out []string
	for _, n := range named {
		k, _ := lookup(n.Spec.Kind)
		for _, metric := range k.Events {
			if len(named) > 1 {
				metric = n.Name + "." + metric
			}
			out = append(out, metric)
		}
	}
	return out
}

// checkToken refuses --token with several sources, which couldn't all
// use it.
func checkToken(token string, sources int) error {
	if token != "" && sources > 1 {
		return errors.New("--token is for a single source; with several, each reads its own variable (SENTRY_AUTH_TOKEN, BETTERSTACK_API_TOKEN, ...)")
	}
	return nil
}

// describeSources writes the sources for the log: the spec of one, or
// each one's name and spec.
func describeSources(named []source.Named) string {
	if len(named) == 1 {
		return "source: " + named[0].Spec.String()
	}
	parts := make([]string, len(named))
	for i, n := range named {
		parts[i] = fmt.Sprintf("%s (%s)", n.Name, n.Spec)
	}
	return "sources: " + strings.Join(parts, ", ")
}

// openSources opens every source; several run as one, their metrics
// prefixed with their names.
func openSources(named []source.Named, env source.Env) (source.Source, error) {
	return watchSources(named, func(sp source.Spec) (source.Source, []string, error) {
		src, err := source.Open(sp, env)
		if err != nil {
			return nil, nil, err
		}
		var events []string
		if k, ok := source.Lookup(sp.Kind); ok {
			events = k.Events
		}
		return src, events, nil
	})
}

// watchSources opens each source with open, which also gives its event
// metrics, watches whether a polled one's data is current (see
// source.Watch), and merges several into one.
func watchSources(named []source.Named, open func(source.Spec) (source.Source, []string, error)) (source.Source, error) {
	watched := func(n source.Named) (source.Source, error) {
		src, events, err := open(n.Spec)
		if err != nil {
			return nil, err
		}
		return source.Watch(n.Name, src, n.StaleAfter, events), nil
	}
	if len(named) == 1 {
		return watched(named[0])
	}
	parts := make([]source.Part, len(named))
	for i, n := range named {
		src, err := watched(n)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", n.Name, err)
		}
		parts[i] = source.Part{Name: n.Name, Source: src}
	}
	return source.Merge(parts), nil
}

// loadMapping loads a mapping file and checks it, and that it suits the
// sources it'll be used with (none to skip that).
func loadMapping(f assets.File, sources []source.Named) (mapping.Mapping, error) {
	m, err := mapping.Load(f.FS, f.Path)
	if err != nil {
		return mapping.Mapping{}, fmt.Errorf("mapping: %w", err)
	}
	issues := append(mapping.Validate(m), checkMappingSources(m, sources)...)
	if len(issues) > 0 {
		msgs := make([]string, len(issues))
		for i, issue := range issues {
			msgs[i] = issue.Error()
		}
		return mapping.Mapping{}, fmt.Errorf("mapping %s:\n  - %s", f, strings.Join(msgs, "\n  - "))
	}
	return m, nil
}

// checkMappingSources checks that a mapping suits its sources: the kind
// of one, or the names that prefix several's metrics.
func checkMappingSources(m mapping.Mapping, sources []source.Named) []error {
	switch {
	case len(sources) == 1:
		if k, ok := source.Lookup(sources[0].Spec.Kind); ok {
			return mapping.CheckSource(m, k)
		}
	case len(sources) > 1:
		names := make([]string, len(sources))
		for i, n := range sources {
			names[i] = n.Name
		}
		return mapping.CheckSources(m, names)
	}
	return nil
}

// warnUnbound logs the theme's required inputs the mapping doesn't
// provide; optional ones are left unbound by design. They aren't
// fatal - a mapping may reasonably have nothing for, say, "quirks" - but
// those sounds will sit at their minimum.
func warnUnbound(m mapping.Mapping, th theme.Theme) {
	if missing := mapping.Unbound(m, theme.Required(th)); len(missing) > 0 {
		log.Printf("warning: theme %q uses inputs the mapping doesn't provide (they'll read as 0): %s",
			th.Name, strings.Join(missing, ", "))
	}
}

// removedFlags maps the flags --source and --output replaced to their new
// form.
var removedFlags = map[string]string{
	"aliases":             "--mappings NAME (and --source now picks the mapping named after it)",
	"simulate":            "--source simulate",
	"service-id":          "--source fastly:service=SID",
	"prometheus-url":      "--source prometheus:URL",
	"prometheus-interval": "--source prometheus:interval=5s",
	"wikipedia-wikis":     "--source wikipedia:wikis=enwiki+dewiki",
	"midi-out":            "--output midi-file:PATH",
	"midi-port":           "--output midi:PORT",
	"midi-virtual":        "--output midi-virtual:NAME",
	"osc":                 "--output osc:HOST:PORT",
	"osc-prefix":          "--output osc:HOST:PORT,prefix=/PREFIX",
	"sample-player":       "--output without speakers (e.g. just --output osc:HOST:PORT)",
}

// checkRemovedFlags points anyone using an old flag at its replacement.
func checkRemovedFlags(args []string) error {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		if replacement, ok := removedFlags[name]; ok {
			return fmt.Errorf("%s has been replaced: use %s", arg, replacement)
		}
	}
	return nil
}

// stringList is a flag that can be given more than once.
type stringList []string

func (l *stringList) String() string     { return strings.Join(*l, " ") }
func (l *stringList) Set(v string) error { *l = append(*l, v); return nil }

type outputOptions struct {
	// mapping is the theme's, for outputs such as lights to bind to its
	// inputs.
	mapping   mapping.Mapping
	soundFont string
	// clock times the outputs' notes: the wall clock, or a render's.
	clock clock.Clock
	seed  int64
	// start the mixer in time; a render steps it instead.
	start bool
}

// outputs is everything buildOutput started.
type outputs struct {
	// events takes the theme engine's events.
	events output.Output
	// player is the sample player, if any, for hot reloads to update.
	player *sampler.Player
	// mixer mixes the speakers and audio files, if there are any.
	mixer *audio.Mixer
	// rebind tells the outputs that bind to the theme's names about a
	// reload that changes them.
	rebind []output.Rebinder
	// watch are the outputs with files of their own to hot-reload.
	watch []output.Watcher
	// tick hands a tick's raw metrics to the outputs that record them.
	tick func(timestamp int64, metrics map[string]float64)
	// close finishes everything; it's safe to call more than once.
	close func()
}

// buildOutput starts the outputs the --output specs ask for. Speakers and
// files get one mix of the sample player, when the theme has samples, and
// the SoundFont synth, when one is given. Telemetry files get the raw
// metrics. The other kinds take events directly. With nothing that takes
// events (a note-only theme played to the speakers with no SoundFont, say)
// it falls back to printing them, so a theme can still be exercised with
// no audio at all.
func buildOutput(th theme.Theme, specs []output.Spec, opts outputOptions) (*outputs, error) {
	out := &outputs{}
	var events []output.Output
	var ticks []output.TickObserver
	var closers []func()
	soundFont := opts.soundFont
	env := output.Env{Clock: opts.clock, SampleRate: sampleRate, Names: names(th, opts.mapping)}

	// Close whatever was already started if a later output fails.
	fail := func(err error) (*outputs, error) {
		for _, c := range closers {
			c()
		}
		return nil, err
	}

	kinds := make([]output.Kind, len(specs))
	for i, spec := range specs {
		k, ok := output.Lookup(spec.Kind)
		if !ok {
			return nil, fmt.Errorf("--output %s: unknown output", spec)
		}
		if k.Check != nil {
			if err := k.Check(spec, env); err != nil {
				return nil, err
			}
		}
		kinds[i] = k
	}

	var audioSpecs []output.Spec
	for i, spec := range specs {
		k := kinds[i]
		if k.Sink != nil {
			audioSpecs = append(audioSpecs, spec)
			continue
		}
		o, err := k.Open(spec, env)
		if err != nil {
			return fail(err)
		}
		if c, ok := o.(io.Closer); ok {
			kind := spec.Kind
			closers = append(closers, func() {
				if err := c.Close(); err != nil {
					log.Printf("%s: %v", kind, err)
				}
			})
		}
		if !k.NoEvents {
			events = append(events, o)
		}
		if t, ok := o.(output.TickObserver); ok {
			ticks = append(ticks, t)
		}
		if r, ok := o.(output.Rebinder); ok {
			out.rebind = append(out.rebind, r)
		}
		if w, ok := o.(output.Watcher); ok {
			out.watch = append(out.watch, w)
		}
	}

	if soundFont != "" && len(audioSpecs) == 0 {
		return fail(fmt.Errorf("--soundfont plays through the speakers or into a file, but there's no --output speakers or file"))
	}

	// The sample player and the SoundFont synth render into one mix for the
	// speakers and files. Without either, sample sounds are left to the
	// other outputs (another program might play them from OSC).
	groups := sampleGroups(th)
	if len(groups) == 0 && soundFont == "" {
		for _, spec := range audioSpecs {
			if k, _ := output.Lookup(spec.Kind); k.WritesFile {
				return fail(fmt.Errorf("--output %s: nothing to record: the theme has no sample sounds, and note sounds need --soundfont", spec))
			}
		}
	}
	if len(audioSpecs) > 0 && (len(groups) > 0 || soundFont != "") {
		mixer := audio.NewMixer(sampleRate)

		if len(groups) > 0 {
			p := sampler.NewPlayer(sampleRate, opts.seed)
			for _, dir := range groups {
				if err := p.LoadGroup(dir, th.FS(), dir); err != nil {
					return fail(fmt.Errorf("loading sample group %s: %w", dir, err))
				}
			}
			out.player = p
			events = append(events, p)
			mixer.AddSource(p)
		}

		if soundFont != "" {
			sf, err := synth.NewSoundFontOutput(soundFont, sampleRate, opts.clock)
			if err != nil {
				return fail(fmt.Errorf("starting SoundFont output: %w", err))
			}
			events = append(events, sf)
			mixer.AddSource(sf)
		}

		// Sinks open last, so nothing above has to close them on failure.
		// Without speakers, the mixer keeps time by the clock.
		for _, spec := range audioSpecs {
			k, _ := output.Lookup(spec.Kind)
			sink, err := k.Sink(spec, env)
			if err != nil {
				_ = mixer.Close()
				return fail(err)
			}
			mixer.AddSink(sink)
		}

		if opts.start {
			mixer.Start()
		}
		closers = append(closers, func() {
			if err := mixer.Close(); err != nil {
				log.Printf("audio: %v", err)
			}
		})
		out.mixer = mixer
	}

	switch {
	case len(events) == 0 && len(ticks) > 0:
		out.events = output.Discard{} // just recording telemetry
	case len(events) == 0:
		out.events = output.NewConsole()
	case len(events) == 1:
		out.events = events[0]
	default:
		out.events = output.NewMulti(events...)
	}

	out.tick = func(ts int64, raw map[string]float64) {
		for _, t := range ticks {
			t.OnTick(ts, raw)
		}
	}

	var once sync.Once
	out.close = func() {
		once.Do(func() {
			for _, c := range closers {
				c()
			}
		})
	}
	return out, nil
}

// watchFile polls path once a second and calls apply when it changes.
// apply is expected to leave the running state untouched on error, so an
// invalid or broken edit is logged and ignored rather than crashing or
// going silent mid-installation.
func watchFile(path string, apply func() error) {
	var lastMod time.Time
	if info, err := os.Stat(path); err == nil {
		lastMod = info.ModTime()
	}

	for range time.Tick(time.Second) {
		info, err := os.Stat(path)
		if err != nil || !info.ModTime().After(lastMod) {
			continue
		}
		lastMod = info.ModTime()

		if err := apply(); err != nil {
			log.Printf("hot reload: %s: %v", path, err)
		}
	}
}

// reloader applies hot-reloaded theme and mapping files. It remembers the
// current pair so each side can be checked against the other.
type reloader struct {
	themeFile, mappingFile assets.File
	sources                []source.Named

	engine      *theme.Engine
	conditioner *mapping.Conditioner
	player      *sampler.Player
	rebind      []output.Rebinder

	// events are the metrics the sources report as events.
	events []string

	mu      sync.Mutex
	theme   theme.Theme
	mapping mapping.Mapping
}

func (r *reloader) reloadTheme() error {
	newTheme, err := theme.Load(r.themeFile.FS, r.themeFile.Path)
	if err != nil {
		return fmt.Errorf("%v (keeping previous theme)", err)
	}
	if issues := theme.Validate(newTheme); len(issues) > 0 {
		msgs := make([]string, len(issues))
		for i, issue := range issues {
			msgs[i] = issue.Error()
		}
		return fmt.Errorf("%d problem(s) found, keeping previous theme:\n  - %s", len(issues), strings.Join(msgs, "\n  - "))
	}
	if r.player != nil {
		if err := reloadSampleGroups(r.player, newTheme); err != nil {
			return fmt.Errorf("%v (keeping previous theme)", err)
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	warnUnbound(r.mapping, newTheme)
	r.rebindOutputs(newTheme, r.mapping)
	r.engine.Reload(newTheme)
	r.theme = newTheme
	log.Printf("hot reload: %s: reloaded (%d sounds)", r.themeFile, len(newTheme.Sounds))
	return nil
}

func (r *reloader) reloadMapping() error {
	m, err := loadMapping(r.mappingFile, r.sources)
	if err != nil {
		return fmt.Errorf("%v\n(keeping previous mapping)", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	// A source that runs queries was opened with the old ones, so only
	// conditioning can change live.
	if len(r.sources) == 1 {
		kind := r.sources[0].Spec.Kind
		if k, _ := source.Lookup(kind); k.Reads == source.Queries && !sameQueries(m, r.mapping) {
			return fmt.Errorf("the %s source's queries changed; restart to apply them (keeping previous mapping)", kind)
		}
	}
	warnUnbound(m, r.theme)
	r.rebindOutputs(r.theme, m)
	r.conditioner.Reload(m)
	if r.events != nil {
		r.engine.SetEventInputs(mapping.EventInputs(m, r.events))
	}
	r.mapping = m
	log.Printf("hot reload: %s: reloaded (%d inputs)", r.mappingFile, len(m.Inputs))
	return nil
}

// rebindOutputs tells the outputs that bind to the theme's inputs and
// sounds, such as lights, about a new theme or mapping.
func (r *reloader) rebindOutputs(th theme.Theme, m mapping.Mapping) {
	n := names(th, m)
	for _, o := range r.rebind {
		o.Rebind(n)
	}
}

func sameQueries(a, b mapping.Mapping) bool {
	qa, qb := a.Queries(), b.Queries()
	if len(qa) != len(qb) {
		return false
	}
	for k, v := range qa {
		if qb[k] != v {
			return false
		}
	}
	return true
}

func reloadSampleGroups(player *sampler.Player, th theme.Theme) error {
	for _, dir := range sampleGroups(th) {
		if err := player.LoadGroup(dir, th.FS(), dir); err != nil {
			return fmt.Errorf("sample group %s: %w", dir, err)
		}
	}
	return nil
}

// sampleGroups returns the distinct sample_group directories a theme
// references, in a stable order.
func sampleGroups(th theme.Theme) []string {
	seen := make(map[string]bool)
	var groups []string
	for _, sound := range th.Sounds {
		if sound.SampleGroup == "" || seen[sound.SampleGroup] {
			continue
		}
		seen[sound.SampleGroup] = true
		groups = append(groups, sound.SampleGroup)
	}
	return groups
}
