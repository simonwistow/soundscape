package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/simonwistow/soundscape/internal/assets"
	"github.com/simonwistow/soundscape/internal/audio"
	"github.com/simonwistow/soundscape/internal/clock"
	"github.com/simonwistow/soundscape/internal/fastly"
	_ "github.com/simonwistow/soundscape/internal/hue" // the hue and hue-entertainment lights drivers
	"github.com/simonwistow/soundscape/internal/lights"
	"github.com/simonwistow/soundscape/internal/mapping"
	"github.com/simonwistow/soundscape/internal/midi"
	"github.com/simonwistow/soundscape/internal/osc"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/prometheus"
	"github.com/simonwistow/soundscape/internal/record"
	"github.com/simonwistow/soundscape/internal/render"
	"github.com/simonwistow/soundscape/internal/sampler"
	"github.com/simonwistow/soundscape/internal/source"
	"github.com/simonwistow/soundscape/internal/synth"
	"github.com/simonwistow/soundscape/internal/telemetry"
	"github.com/simonwistow/soundscape/internal/theme"
	"github.com/simonwistow/soundscape/internal/wikipedia"
)

const sampleRate = 44100

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "validate":
			runValidate(os.Args[2:])
			return
		case "soundfont-presets":
			runSoundFontPresets(os.Args[2:])
			return
		case "midi-ports":
			runMIDIPorts()
			return
		case "hue-pair":
			runHuePair(os.Args[2:])
			return
		case "lights-list":
			runLightsList()
			return
		case "themes":
			runThemes()
			return
		case "export":
			runExport(os.Args[2:])
			return
		case "version", "--version":
			fmt.Println("soundscape", buildVersion())
			return
		}
	}

	var (
		sourceFlag   = flag.String("source", "", "where the telemetry comes from (default fastly if FASTLY_SERVICE_ID is set, else simulate):"+source.Help())
		mappingsFlag = flag.String("mappings", "", "mapping from the source's metrics to the theme's inputs: a name (mappings/NAME.yaml if there is one, else the built-in one) or a path (default: the one named after the source, e.g. wikipedia for --source wikipedia:wikis=enwiki)")
		token        = flag.String("token", os.Getenv("FASTLY_API_TOKEN"), "Fastly API token")

		themeFlag = flag.String("theme", "forest", "the theme: a name (themes/NAME/ if there is one, else the built-in one; see soundscape themes) or a path to a theme.yaml or its directory")
		soundFont = flag.String("soundfont", "", "optional SF2 SoundFont, to play note and cc sounds through the speakers and into recordings")
		verbose   = flag.Bool("verbose", false, "log telemetry")
		seed      = flag.Int64("seed", 0, "random seed for probabilistic events (0 = random each run)")
		watch     = flag.Bool("watch", true, "reload the theme and mapping files automatically when they change")
		duration  = flag.Duration("duration", 0, "stop after this much soundscape (e.g. 10m; 0 = run until stopped, or a recording ends). With a source that can be replayed (simulate, file) and only offline outputs (file, midi-file, console), it renders as fast as it can instead of in real time")
	)
	var outputs stringList
	flag.Var(&outputs, "output", "where the soundscape goes; repeat for several:"+output.Help())
	if err := checkRemovedFlags(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	flag.Parse()

	specs, err := output.ParseSpecs(outputs)
	if err != nil {
		log.Fatal(err)
	}

	srcSpec, mappingFile, err := pickSource(*sourceFlag, *mappingsFlag)
	if err != nil {
		log.Fatal(err)
	}
	m, err := loadMapping(mappingFile, srcSpec.Kind)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("source: %s, mapping: %s", srcSpec, mappingFile)

	src, err := buildSource(srcSpec, m, *token, *verbose)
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
	fast := ends && steppable && offline(specs)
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
			themeFile: themeFile, mappingFile: mappingFile, sourceKind: srcSpec.Kind,
			engine: engine, conditioner: conditioner, player: outs.player,
			lights: outs.lights, theme: th, mapping: m,
		}
		if !themeFile.BuiltIn {
			go watchFile(themeFile.Path, r.reloadTheme)
		}
		if !mappingFile.BuiltIn {
			go watchFile(mappingFile.Path, r.reloadMapping)
		}
		for _, lo := range outs.lights {
			lr := &lightsReloader{out: lo, mu: &r.mu, theme: &r.theme, mapping: &r.mapping}
			go watchFile(lo.path, lr.reload)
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

// offline reports whether every output can take events as fast as they
// come, rather than as they'd happen.
func offline(specs []output.Spec) bool {
	for _, spec := range specs {
		switch spec.Kind {
		case "file", "midi-file", "console", "telemetry":
		case "lights":
			// Real lights keep pace with the world; a preview needn't.
			if preview, _ := previewLights(spec); !preview {
				return false
			}
		default:
			return false
		}
	}
	return true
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

// pickSource works out the source and the mapping file: --source, else
// fastly if FASTLY_SERVICE_ID is set, else simulate; and --mappings, else
// the mapping named after the source. A recording's metrics could be
// anyone's, so a file source needs --mappings, unless it's an access log
// or a packet capture, whose metrics soundscape names.
func pickSource(sourceFlag, mappingsFlag string) (source.Spec, assets.File, error) {
	if sourceFlag == "" {
		sourceFlag = "simulate"
		if os.Getenv("FASTLY_SERVICE_ID") != "" {
			sourceFlag = "fastly"
		}
	}
	spec, err := source.ParseSpec(sourceFlag)
	if err != nil {
		return source.Spec{}, assets.File{}, err
	}
	if mappingsFlag == "" {
		mappingsFlag = spec.Kind
		if spec.Kind == "file" {
			// Counted formats have metrics of soundscape's own naming,
			// and a mapping to match.
			format := spec.Options["format"]
			if format == "" {
				format = telemetry.FormatOf(spec.Target)
			}
			if format != "apache" && format != "pcap" {
				return source.Spec{}, assets.File{}, fmt.Errorf("--source %s: say whose metrics the file holds with --mappings, e.g. --mappings fastly", sourceFlag)
			}
			mappingsFlag = format
		}
	}
	f, err := assets.Mapping(mappingsFlag)
	return spec, f, err
}

// loadMapping loads a mapping file and checks it, and that it suits the
// kind of source it'll be used with ("" to skip that).
func loadMapping(f assets.File, sourceKind string) (mapping.Mapping, error) {
	m, err := mapping.Load(f.FS, f.Path)
	if err != nil {
		return mapping.Mapping{}, fmt.Errorf("mapping: %w", err)
	}
	issues := mapping.Validate(m)
	if sourceKind != "" {
		issues = append(issues, mapping.CheckSource(m, sourceKind)...)
	}
	if len(issues) > 0 {
		msgs := make([]string, len(issues))
		for i, issue := range issues {
			msgs[i] = issue.Error()
		}
		return mapping.Mapping{}, fmt.Errorf("mapping %s:\n  - %s", f, strings.Join(msgs, "\n  - "))
	}
	return m, nil
}

// warnUnbound logs theme inputs the mapping doesn't provide. They aren't
// fatal - a mapping may reasonably have nothing for, say, "quirks" - but
// those sounds will sit at their minimum.
func warnUnbound(m mapping.Mapping, th theme.Theme) {
	if missing := mapping.Unbound(m, theme.Inputs(th)); len(missing) > 0 {
		log.Printf("warning: theme %q uses inputs the mapping doesn't provide (they'll read as 0): %s",
			th.Name, strings.Join(missing, ", "))
	}
}

// buildSource starts the source spec names, with the mapping for the
// Prometheus queries.
func buildSource(spec source.Spec, m mapping.Mapping, token string, verbose bool) (source.Source, error) {
	var err error
	switch spec.Kind {
	case "simulate":
		return &source.Simulation{}, nil

	case "fastly":
		service := spec.Options["service"]
		if service == "" {
			service = os.Getenv("FASTLY_SERVICE_ID")
		}
		if service == "" || token == "" {
			return nil, fmt.Errorf("the fastly source needs a service (fastly:service=SID or FASTLY_SERVICE_ID) and a token (--token or FASTLY_API_TOKEN)")
		}
		return fastly.Source{Client: fastly.NewClient(token, service), Verbose: verbose}, nil

	case "prometheus":
		url := spec.Target
		if url == "" {
			url = envOr("PROMETHEUS_URL", "http://localhost:9090")
		}
		interval := time.Second
		if v, ok := spec.Options["interval"]; ok {
			interval, err = time.ParseDuration(v)
			if err != nil || interval <= 0 {
				return nil, fmt.Errorf("prometheus interval %q isn't a duration such as 5s", v)
			}
		}
		return prometheus.Source{
			Client:   prometheus.NewClient(url),
			Queries:  m.Queries(),
			Interval: interval,
			Verbose:  verbose,
		}, nil

	case "wikipedia":
		var wikis []string
		for _, w := range strings.Split(spec.Options["wikis"], "+") {
			if w = strings.TrimSpace(w); w != "" {
				wikis = append(wikis, w)
			}
		}
		return wikipedia.Source{Wikis: wikis, Verbose: verbose}, nil

	case "file":
		loop := false
		if v, ok := spec.Options["loop"]; ok {
			loop, err = strconv.ParseBool(v)
			if err != nil {
				return nil, fmt.Errorf("file loop=%q: want true or false", v)
			}
		}
		speed := 1.0
		if v, ok := spec.Options["speed"]; ok {
			speed, err = strconv.ParseFloat(strings.TrimSuffix(v, "x"), 64)
			if err != nil || speed <= 0 || math.IsInf(speed, 0) {
				return nil, fmt.Errorf("file speed=%q: want a number above 0, e.g. 60 (an hour a minute) or 0.5", v)
			}
		}
		recording, err := telemetry.ReadWith(spec.Target, telemetry.Options{
			Format:    spec.Options["format"],
			LogFormat: spec.Options["logformat"],
		})
		if err != nil {
			return nil, err
		}
		log.Printf("file: %s: %s", spec.Target, recording.Describe())
		if speed != 1 {
			length := time.Duration(recording.End()-recording.Start()+1) * time.Second
			log.Printf("file: at %gx, playing in %v", speed, (time.Duration(float64(length) / speed)).Round(time.Second))
		}
		return &telemetry.Source{Recording: recording, Loop: loop, Speed: speed, Verbose: verbose}, nil

	default:
		return nil, fmt.Errorf("source %q is not implemented yet", spec.Kind)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// runValidate implements `soundscape validate [--source S] [--mappings M]
// <theme>`: load the theme, by name or path, and report every problem theme.Validate
// finds, plus, with --source or --mappings, the mapping's own problems,
// whether it suits the source, and any theme inputs it leaves unbound. The
// mapping is picked as for a run. Exits non-zero if anything is found.
func runValidate(args []string) {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	sourceFlag := fs.String("source", "", "also check the mapping for this source against the theme")
	mappingsFlag := fs.String("mappings", "", "also check this mapping (a name or a path) against the theme")
	lightsFlag := fs.String("lights", "", "also check this lights file against the theme")
	if err := checkRemovedFlags(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fs.Parse(args)

	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: soundscape validate [--source source] [--mappings mapping] [--lights lights.yaml] <theme name or theme.yaml>")
		os.Exit(2)
	}
	themeFile, err := assets.Theme(fs.Arg(0))
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	path := themeFile.String()

	th, err := theme.Load(themeFile.FS, themeFile.Path)
	if err != nil {
		fmt.Printf("%s: failed to load: %v\n", path, err)
		os.Exit(1)
	}
	issues := theme.Validate(th)
	var checkedMapping mapping.Mapping

	if *sourceFlag != "" || *mappingsFlag != "" {
		var mappingFile assets.File
		kind := ""
		if *sourceFlag != "" {
			spec, f, err := pickSource(*sourceFlag, *mappingsFlag)
			if err != nil {
				fmt.Println(err)
				os.Exit(1)
			}
			mappingFile, kind = f, spec.Kind
		} else if mappingFile, err = assets.Mapping(*mappingsFlag); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		mappingPath := mappingFile.String()
		m, err := mapping.Load(mappingFile.FS, mappingFile.Path)
		if err != nil {
			fmt.Printf("%s: failed to load: %v\n", mappingPath, err)
			os.Exit(1)
		}
		for _, issue := range mapping.Validate(m) {
			issues = append(issues, fmt.Errorf("%s: %w", mappingPath, issue))
		}
		if kind != "" {
			for _, issue := range mapping.CheckSource(m, kind) {
				issues = append(issues, fmt.Errorf("%s: %w", mappingPath, issue))
			}
		}
		checkedMapping = m
		for _, name := range mapping.Unbound(m, theme.Inputs(th)) {
			issues = append(issues, fmt.Errorf("input %q is used by the theme but not provided by %s", name, mappingPath))
		}
	}

	if *lightsFlag != "" {
		cfg, err := lights.Load(assets.Disk{}, *lightsFlag)
		if err != nil {
			issues = append(issues, err)
		} else {
			// Without --source or --mappings, only the theme's own inputs
			// are known.
			for _, issue := range cfg.Check(lightChannels(th, checkedMapping)) {
				issues = append(issues, fmt.Errorf("%s: %w", *lightsFlag, issue))
			}
		}
	}

	if len(issues) == 0 {
		fmt.Printf("%s: OK (%d sounds, inputs: %s)\n", path, len(th.Sounds), strings.Join(theme.Inputs(th), ", "))
		return
	}

	fmt.Printf("%s: %d problem(s) found\n", path, len(issues))
	for _, issue := range issues {
		fmt.Printf("  - %v\n", issue)
	}
	os.Exit(1)
}

// runMIDIPorts implements `soundscape midi-ports`: list the MIDI output
// ports --midi-port can send to.
func runMIDIPorts() {
	ports, err := midi.Ports()
	if err != nil {
		log.Fatal(err)
	}
	if len(ports) == 0 {
		fmt.Println("no MIDI output ports (use --midi-virtual to create one)")
		return
	}
	for _, p := range ports {
		fmt.Println(p)
	}
}

// runSoundFontPresets implements `soundscape soundfont-presets <file.sf2>`:
// list the instruments a theme's program and bank can pick from it.
func runSoundFontPresets(args []string) {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: soundscape soundfont-presets <file.sf2>")
		os.Exit(2)
	}
	presets, err := synth.Presets(args[0])
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("bank  program  name")
	for _, p := range presets {
		fmt.Printf("%4d  %7d  %s\n", p.Bank, p.Program, p.Name)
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
	// mapping is the theme's, for lights to bind to its inputs.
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
	// lights are the lights outputs, for hot reloads to update.
	lights []lightsOutput
	// tick records a tick's raw metrics, for --output telemetry.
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
	var outs []output.Output
	var closers []func()
	var player *sampler.Player
	var mixer *audio.Mixer
	var lightOuts []lightsOutput
	soundFont := opts.soundFont

	// Close whatever was already started if a later output fails.
	fail := func(err error) (*outputs, error) {
		for _, c := range closers {
			c()
		}
		return nil, err
	}

	// Telemetry files are written from the source's goroutine and closed
	// from a signal handler's, so they share a lock.
	var telemetryMu sync.Mutex
	var recorders []*telemetry.Writer
	recordingTelemetry := false

	var audioSpecs []output.Spec
	for _, spec := range specs {
		switch spec.Kind {
		case "speakers":
			audioSpecs = append(audioSpecs, spec)

		case "file":
			if err := record.Check(spec.Target, sampleRate, spec.Options); err != nil {
				return fail(err)
			}
			audioSpecs = append(audioSpecs, spec)

		case "console":
			outs = append(outs, output.NewConsole())

		case "lights":
			lo, err := openLights(spec, th, opts.mapping)
			if err != nil {
				return fail(err)
			}
			lightOuts = append(lightOuts, lo)
			outs = append(outs, lo.lights)
			closers = append(closers, func() {
				if err := lo.lights.Close(); err != nil {
					log.Printf("lights: %v", err)
				}
			})

		case "telemetry":
			recordingTelemetry = true
			w, err := telemetry.CreateWriter(spec.Target, spec.Options["format"])
			if err != nil {
				return fail(err)
			}
			log.Printf("recording telemetry to %s", spec.Target)
			recorders = append(recorders, w)
			path := spec.Target
			closers = append(closers, func() {
				telemetryMu.Lock()
				defer telemetryMu.Unlock()
				if err := w.Close(); err != nil {
					log.Printf("telemetry: %v", err)
					return
				}
				log.Printf("telemetry: wrote %s", path)
			})

		case "midi-file":
			path := spec.Target
			m := midi.NewVirtualOutput(path, opts.clock)
			outs = append(outs, m)
			closers = append(closers, func() {
				if err := m.Close(); err != nil {
					log.Printf("midi: failed to write %s: %v", path, err)
					return
				}
				log.Printf("midi: wrote %s", path)
			})

		case "midi", "midi-virtual":
			var live *midi.LiveOutput
			var err error
			if spec.Kind == "midi" {
				live, err = midi.OpenPort(spec.Target)
			} else {
				live, err = midi.OpenVirtual(spec.Target)
			}
			if err != nil {
				return fail(err)
			}
			log.Printf("midi: sending to %s", live)
			outs = append(outs, live)
			closers = append(closers, func() {
				if err := live.Close(); err != nil {
					log.Printf("midi: closing %s: %v", live, err)
				}
			})

		case "osc":
			prefix := "/soundscape"
			if p, ok := spec.Options["prefix"]; ok {
				prefix = p
			}
			o, err := osc.Dial(spec.Target, prefix)
			if err != nil {
				return fail(err)
			}
			log.Printf("osc: sending to %s", o)
			outs = append(outs, o)
			closers = append(closers, func() { _ = o.Close() })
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
			if spec.Kind == "file" {
				return fail(fmt.Errorf("--output file:%s: nothing to record: the theme has no sample sounds, and note sounds need --soundfont", spec.Target))
			}
		}
	}
	if len(audioSpecs) > 0 && (len(groups) > 0 || soundFont != "") {
		mixer = audio.NewMixer(sampleRate)

		if len(groups) > 0 {
			p := sampler.NewPlayer(sampleRate, opts.seed)
			for _, dir := range groups {
				if err := p.LoadGroup(dir, th.FS(), dir); err != nil {
					return fail(fmt.Errorf("loading sample group %s: %w", dir, err))
				}
			}
			player = p
			outs = append(outs, p)
			mixer.AddSource(p)
		}

		if soundFont != "" {
			sf, err := synth.NewSoundFontOutput(soundFont, sampleRate, opts.clock)
			if err != nil {
				return fail(fmt.Errorf("starting SoundFont output: %w", err))
			}
			outs = append(outs, sf)
			mixer.AddSource(sf)
		}

		// Sinks open last, so nothing above has to close them on failure.
		// Without speakers, the mixer keeps time by the clock.
		var files []string
		for _, spec := range audioSpecs {
			var sink audio.Sink
			var err error
			switch spec.Kind {
			case "speakers":
				sink, err = audio.NewSpeakers(sampleRate)
				if err != nil {
					err = fmt.Errorf("opening the audio device: %w", err)
				}
			case "file":
				sink, err = record.Create(spec.Target, sampleRate, spec.Options)
				files = append(files, spec.Target)
				if err == nil {
					log.Printf("recording to %s", spec.Target)
				}
			}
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
			for _, f := range files {
				log.Printf("wrote %s", f)
			}
		})
	}

	var events output.Output
	switch {
	case len(outs) == 0 && recordingTelemetry:
		events = output.Discard{} // just recording telemetry
	case len(outs) == 0:
		events = output.NewConsole()
	case len(outs) == 1:
		events = outs[0]
	default:
		events = output.NewMulti(outs...)
	}

	// A recorder that fails stops, with a message, and the rest carry on.
	failed := make(map[*telemetry.Writer]bool)
	tick := func(ts int64, raw map[string]float64) {
		telemetryMu.Lock()
		defer telemetryMu.Unlock()
		for _, w := range recorders {
			if failed[w] {
				continue
			}
			if err := w.Write(ts, raw); err != nil {
				log.Printf("telemetry: %v (stopped recording it)", err)
				failed[w] = true
			}
		}
	}

	var once sync.Once
	closeAll := func() {
		once.Do(func() {
			for _, c := range closers {
				c()
			}
		})
	}

	return &outputs{events: events, player: player, mixer: mixer, lights: lightOuts, tick: tick, close: closeAll}, nil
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
	sourceKind             string

	engine      *theme.Engine
	conditioner *mapping.Conditioner
	player      *sampler.Player
	lights      []lightsOutput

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
	r.warnLights(newTheme, r.mapping)
	r.engine.Reload(newTheme)
	r.theme = newTheme
	log.Printf("hot reload: %s: reloaded (%d sounds)", r.themeFile, len(newTheme.Sounds))
	return nil
}

func (r *reloader) reloadMapping() error {
	m, err := loadMapping(r.mappingFile, r.sourceKind)
	if err != nil {
		return fmt.Errorf("%v\n(keeping previous mapping)", err)
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	// The running Prometheus source was built with the old queries, so
	// only conditioning can change live.
	if r.sourceKind == "prometheus" && !sameQueries(m, r.mapping) {
		return fmt.Errorf("Prometheus queries changed; restart to apply them (keeping previous mapping)")
	}
	warnUnbound(m, r.theme)
	r.warnLights(r.theme, m)
	r.conditioner.Reload(m)
	r.mapping = m
	log.Printf("hot reload: %s: reloaded (%d inputs)", r.mappingFile, len(m.Inputs))
	return nil
}

// warnLights warns about lights bindings a new theme or mapping leaves
// without a channel, and tells the lights which input each sound follows.
func (r *reloader) warnLights(th theme.Theme, m mapping.Mapping) {
	ch := lightChannels(th, m)
	for _, lo := range r.lights {
		if cfg, err := lights.Load(assets.Disk{}, lo.path); err == nil {
			for _, issue := range cfg.Check(ch) {
				log.Printf("warning: %s: %v (it'll read as 0)", lo.path, issue)
			}
		}
		lo.lights.SetSounds(ch.Sounds)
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
