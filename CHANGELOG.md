# Changelog

Notable changes to `soundscape`. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project
follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- The music thins when data goes quiet. A polled source (Sentry, Better Stack, Jira or GitHub Actions) counts as stale once its last good poll is more than three poll intervals ago, or `stale_after=`. Only polls count, not webhooks. While stale, its events stop, its event rates read 0, and its levels hold. Each such source adds a `fresh` metric, and `combine: mean` gives the share that are fresh. A mood's new `fresh`, `thin` and `fade` drop the music to `thin` while some data is stale, stop it while none is current, and fade it back in. Its new `mood_thin` input drives a `sample_loop`'s new `muffle:`, a low-pass, so the music sounds distant rather than just quieter. The forest and the bundled live mappings use it; simulate and the other themes are unchanged. Sentry gains `poll_age_s`. A line is logged when a source goes stale and when it comes back. See "When data goes quiet" in README.md.
- Discrete events keep their real spacing. Sentry, Better Stack, Jira and GitHub Actions now report each event with when it happened, and a probabilistic sound with `trigger: events` plays once for each: a poll interval and ten seconds after it, for a polled event, or five seconds after a webhook arrived. `min_gap` (default 1 second) spaces events that happened together, `max_queued` (default 8) caps how many may wait, and drops are logged at most once a minute. Late events play at once rather than in a burst, and events over two minutes late are dropped. The forest's event sounds use it; the buzzer and woodpecker still follow levels. Without events, as under simulate, such a sound plays from its rate as before. See README.md.
- A theme's `mood` sets music for how things are going, as games do: calm while all is well, threat while something is wrong, and recovering once it's been put right but isn't yet confirmed. It follows a `threat` input and, optionally, a `recovering` one. `confirm`, `hold` and `settle` set how long each must last before the mood changes, so a flapping alert doesn't flap the music. The mood provides `mood_calm`, `mood_threat` and `mood_recovering`, which crossfade over `crossfade` seconds, for `sample_loop` beds and lights to follow. See README.md.
- The forest plays production signals, each with a sound of its own: crows for new issues, rustling grass for unhandled errors, a raven for fatal ones, magpies for regressions, a wind chime for resolutions, a frog for each retry attempt, a creaking branch for timeouts, a tawny owl for cron failures and a blackbird's alarm for outages. Its mood is on, with three CC0 music beds for calm, threat and recovering. `mappings/sentry.yaml` and `mappings/betterstack.yaml` bind them, the new `mappings/incidents.yaml` plays both sources together, and `mappings/simulate.yaml` lets them be heard offline. The samples add about 5 MB to a build with `-tags embed`. A theme's new `optional_inputs` lets a mapping leave these out: their sounds stay silent, the mood is silent without `threat`, and `soundscape validate` doesn't ask for them. See README.md.
- The forest has two more distant layers. A village workshop plays Jira's tickets: a hand bell for a new one, footsteps when one moves, a pen for a comment, a woodblock for a resolution and urgent knocking for an SLA breach. Distant industry plays CI builds: machinery and hammering while builds run, steam when one passes, a clank when one fails, and a factory buzzer that keeps sounding while a watched main branch is red. Both are quieter and duller than the forest, for distance, and silent unless a mapping binds them. `mappings/jira.yaml`, `mappings/github.yaml` and `mappings/simulate.yaml` bind them, and the new `mappings/all.yaml` plays Sentry, Better Stack, Jira and GitHub Actions together. The CC0 samples add about 3 MB to a build with `-tags embed`. See README.md.
- `--output lights:FILE` drives coloured lights from the theme's inputs, alongside the soundscape: a lights file binds each light to an input (or the input a sound follows) and a palette, so a lamp can drift from green to red as errors creep in, then brighten. Colours blend in OKLCH, so green to red goes through yellow rather than brown; `rise` and `fall` set how slowly a light follows; `max_brightness` and `quiet` hours keep it from glaring; and a light is only sent changes you'd see. `preview=true` shows the lights on the console instead. See LIGHTS.md and `lights/study.yaml`.
- Philips Hue lights: `driver: hue` sets a lamp over the bridge's REST API, letting it fade to each new colour itself, and `driver: hue-entertainment` streams to an entertainment area about fifty times a second, fast enough for pulses. `soundscape hue pair` pairs with a bridge (press its button) and saves the keys and the bridge's certificate fingerprint, which later connections are checked against, to `secrets/credentials`; `soundscape hue list` shows the bridge's lights and areas.
- `mode: pulse` flashes a light with a sound's events, as bright as each is loud, fading over `decay`; a lights file's `delay` holds pulses back to line them up with the sound. `lights/study-pulse.yaml` flashes a lamp with the forest's birds.
- A palette stop `from` a value is a threshold: the colour changes there at once, rather than blending, and a binding's `hysteresis` (default 0.03) holds it until the value falls back below the threshold by that much, so a value hovering there doesn't flicker. A stop's `brightness` is optional and carries on from the stop before.
- Lights are drawn in segments, from the bottom up, so several bindings can share one gradient lamp, each driving its own `segments`. `mode: meter` fills the segments as the value rises, `mode: spread` slides a stretch of the palette along them, and a pulse with `climb` travels up them. A fixture's `pixels` sets how many segments it's drawn in, and `reverse` turns them the other way up. `lights/study-segments.yaml` shows errors in a Signe's bottom two segments and flashes birds in its top one.
- `driver: hue` can show a gradient lamp's segments as a Hue gradient: `gradient: blend` fades between them, and `gradient: bands` gives each its own stretch. A Hue light has one brightness, so over REST it takes its brightest segment's; `hue-entertainment` lights each segment separately.
- `soundscape validate --lights FILE` checks a lights file against the theme (and the mapping, with `--source` or `--mappings`).
- The speakers can play through more than one audio library: `--output speakers:backend=NAME` picks one, and `soundscape help` lists those built in. oto stays the default; a build with `-tags malgo` adds miniaudio, which needs cgo to build.
- Build tags leave parts out: `nooto`, `nohue`, `nomidi`, `noosc`, `norecord`, `nostream`, `notelemetry`, `nobetterstack`, `nofastly`, `nogithub`, `nojira`, `noprometheus`, `nosentry` and `nowikipedia`. With all of them soundscape builds without cgo. README.md lists what each leaves out.
- `--output stream` serves the soundscape as an MP3 stream on the LAN, as an internet radio station does, for a Sonos system or any other player. It listens on port 8000 and logs the URL to give the player. Only the soundscape is sent, not the machine's other sounds. The response isn't chunked, as Sonos is reported to mishandle that. Up to eight players can listen, and one that falls behind is dropped rather than holding up the soundscape. `sonos=IP` tells that Sonos speaker to play the stream, over UPnP, so no app is needed; a refusal is logged with Sonos's error code.
- `soundscape help` (and `-h`) lists every command, as well as the flags for playing.
- `--source jira` plays Jira Cloud and Jira Service Management. It counts issues created, moved, commented on, resolved and reopened, polls the requests waiting for support and the open SLA breaches, and counts new breaches. It needs an account's email in `JIRA_EMAIL`, an API token in `JIRA_API_TOKEN` (or `--token`), the site, and `projects=` or `JIRA_JQL`. With `listen=` and `JIRA_WEBHOOK_SECRET`, it takes a signed admin webhook, or Jira Automation web requests carrying the secret, and the issue events then come only from those, so none counts twice. `mappings/jira.yaml` is its default mapping, and a build with `-tags nojira` leaves it out. See README.md.
- A Sentry source: `--source sentry:ORG` polls Sentry's events API for transactions, spans, errors, p95 latency and failure rate. It needs a token with `org:read`, from `--token` or `SENTRY_AUTH_TOKEN`, and uses the EU region unless `url=` says otherwise. With `listen=`, it also takes an internal integration's signed webhooks for new and regressed issues, errors and alerts. Error events are also counted when unhandled, when their title says a call failed after retries (with the attempts), when something timed out, and when a scheduled command failed. Uptime and cron monitor outages count on their own, not as issues, and the source polls how many uptime monitors are down and cron monitors failing. `mappings/sentry.yaml` plays it, and README.md explains the setup.
- `--source betterstack` plays Better Stack Uptime: it polls monitors, heartbeats and incidents with a token from `BETTERSTACK_API_TOKEN` (or `--token`), and counts incidents as they start, are acknowledged, resolve and reopen. With `listen=` and `BETTERSTACK_WEBHOOK_SECRET` it also takes Better Stack's incident webhooks, so they count at once. `mappings/betterstack.yaml` is its default mapping, and a build with `-tags nobetterstack` leaves it out. See README.md.
- `--source github:OWNER,repos=a+b` plays GitHub Actions: it polls each repo's workflow runs for the runs queued and in progress, counts runs as they succeed and fail, and notes which repos' watched branch is red, and for how long. The branch is each repo's default branch unless `branch=` says otherwise. It needs a token that can read Actions, from `GITHUB_TOKEN` (or `--token`). Polls are conditional, so an unchanged answer costs no rate limit. With `listen=` and `GITHUB_WEBHOOK_SECRET` it also takes signed `workflow_run`, `workflow_job` and `check_suite` webhooks, so runs count at once. `mappings/github.yaml` is its default mapping, and a build with `-tags nogithub` leaves it out. See README.md.
- `--source` can be given more than once, to play several sources together. Each source's metrics reach the mapping prefixed with its kind, such as `sentry.errors`, or with its `name=`, which every source now takes. Several sources need `--mappings`, can't include `prometheus`, and refuse `--token`. They always play in real time; a `--output telemetry` recording of them replays through one file source. One source works as before, with no prefixes. See README.md.
- A mapping input can combine several metrics with `metrics: [a, b]` and `combine: max` or `sum`, before smoothing and normalising.

### Changed

- Commands that belong to one part of soundscape are grouped under its name: `soundscape midi-ports` is now `soundscape midi ports`, and `soundscape soundfont-presets` is `soundscape soundfont presets`. The old names are gone.
- An unknown command, such as a typo, is an error, rather than being ignored while soundscape plays.
- `soundscape help` lists the `--source` and `--output` kinds alphabetically, now that each part of soundscape brings its own.
- `--token` no longer defaults to `FASTLY_API_TOKEN`; each source reads its own variable.

### Security

- Built with Go 1.27.4, for fixes to `net/http` (GO-2026-6859) and `crypto/x509` (GO-2026-6809).
- Updated `golang.org/x/crypto`, `x/net` and `x/sys`, and `pion/transport`, to their latest versions; govulncheck had flagged the older ones, though soundscape never called the affected code.

## [0.4.0] - 2026-10-20

### Added

- `--theme` takes a name, `--theme road`, as `--mappings` does, as well as a path to a theme or its directory.
- Built with `-tags embed`, the binary carries the bundled themes, their samples and the mappings (about 9 MB), so it plays with nothing beside it, from any directory: `go install -tags embed github.com/simonwistow/soundscape/cmd/soundscape@latest` gives a working command. A copy on disk, under `themes/` or `mappings/` in the current directory, is still used first.
- `soundscape themes` lists the themes and mappings a name can pick, and whether each is on disk or built in.
- `soundscape export forest`, in a binary built with `-tags embed`, copies a built-in theme, samples and all, or a mapping, to disk to edit, where it takes over from the built-in one; `soundscape export wikipedia my-mappings` puts it elsewhere. It never overwrites anything.

### Changed

- `soundscape validate` takes a theme name as well as a path: `soundscape validate --source wikipedia forest`.

## [0.3.0] - 2026-10-10

### Added

- `program` (and `bank`) on a note or cc sound picks its instrument, on a SoundFont or any General MIDI synth: `--soundfont`, live MIDI and `--midi-out` all send it as a program change. `soundscape soundfont-presets file.sf2` lists a SoundFont's instruments. The `pentatonic` theme now plays a vibraphone, an acoustic bass and tubular bells.
- `type: flock` sounds send groups of callers over: flocks arrive at `rate` per second, with `size` members that call `call_rate` times a second for the `pass` seconds a flock takes to go by. Each flock swells in, peaks overhead and fades away as it sweeps across the stereo field, and its members keep their own voices. The forest theme has flocks of starlings on `activity`.
- `type: crowd` sounds gather a crowd whose `size` follows the input, people drifting in and out over a few seconds. Each person has their own voice, place and distance, and calls `call_rate` times a second; an optional `rate` gives outbursts, when everyone calls at once and then tails off. The market theme's shoppers are now a crowd.
- A theme's `weather` makes an input of its own from one of the mapping's: it builds up towards that input's level over `build` seconds, takes `clear` seconds to die away, and `gusts` around its level, so a storm has a slow life of its own rather than following the telemetry tick by tick. The forest theme has a storm on `trouble`, with light and heavy rain and thunder.

- Recording. `--output file:forest.mp3` (or `.wav`) records the soundscape as it plays: with `--output speakers` as well to hear it, or silently, in real time, without. MP3 is 256 kbps unless `bitrate` says otherwise (`file:forest.mp3,bitrate=192`), encoded in pure Go, so the binary still needs nothing else installed.
- `--duration 10m` stops a run after that much soundscape. With the `simulate` source and only offline outputs (`file`, `midi-file`, `console`), it renders as fast as it can instead of in real time: an hour of the forest to MP3 takes well under a minute. With `--seed`, a render is the same every time, to the bit.
- OSC output. `--output osc:host:port` sends every event as an OSC message over UDP, addressed by the sound that made it (e.g. `/soundscape/birds/sample`, with its group, pitch, gain, pan and duration), for SuperCollider, Max, Pure Data and the like. Its `prefix` option changes `/soundscape` (`--output osc:localhost:57120,prefix=/forest`). `examples/osc/supercollider.scd` plays a theme's samples in SuperCollider from them.

### Changed

- `--source` picks the source, and the mapping named after it: `--source wikipedia:wikis=enwiki` reads `mappings/wikipedia.yaml`. `--mappings` (which replaces `--aliases`) picks another mapping, by name or path, and is needed for a recording. Mappings no longer name a source: one that still has `source:` stops with a message saying to remove it. `soundscape validate` takes `--source` and `--mappings` the same way.
- Packet captures as a source: `--source file:lunch.pcap` (or `.pcapng`) counts a capture's packets into per-second metrics (packets and bytes, by protocol; TCP connections opened, reset and closed; distinct hosts and conversations; DNS queries and failed lookups) and plays them through the new `mappings/pcap.yaml`.
- Access logs as a source: `--source file:access.log` counts a web server's access log into per-second metrics (requests, bytes, status classes, methods, distinct clients and, where logged, response times) and plays them through the new `mappings/apache.yaml`. It reads Apache's and nginx's Common and Combined Log Formats, and any other given as `logformat=` in Apache's `LogFormat` syntax.
- Recording telemetry: `--output telemetry:monday.jsonl` (or `.csv`) writes each tick's raw metrics from any source, for `--source file:` to replay; a replay with the same `--seed` sounds exactly like the run.
- Replaying recorded telemetry: `--source file:monday.csv --mappings fastly` plays a recording of a source's metrics through a mapping. `speed=60` makes a time-lapse of it, an hour a minute, each tick averaging the seconds it covers; `speed=0.5` plays it at half speed. It reads CSV, JSON Lines, InfluxDB line protocol and Prometheus/OpenMetrics text, by extension or `format=`. A recording plays a tick a second, holding each series for up to five minutes between samples; labelled series can be named exactly or summed, and Prometheus counters become rates. With offline outputs it renders as fast as it can, start to finish; `loop=true` repeats it forever.
- `--source` takes a source the way `--output` takes an output, `kind[:target][,option=value]`: `simulate`, `wikipedia:wikis=enwiki+dewiki`, `prometheus:http://host:9090,interval=5s`, `fastly:service=SID`. It replaces `--simulate`, `--service-id`, `--prometheus-url`, `--prometheus-interval` and `--wikipedia-wikis`, which now stop with a pointer to their replacement. The Fastly token stays with `--token` or `FASTLY_API_TOKEN`, rather than in a source spec that shows up in logs.
- `--output` says where the soundscape goes, and can be given more than once: `speakers` (the default), `midi:PORT`, `midi-virtual:NAME`, `midi-file:PATH`, `osc:HOST:PORT` and `console`, with options after commas (`osc:localhost:57120,prefix=/forest`). It replaces `--midi-port`, `--midi-virtual` and `--midi-out`, which now stop with a pointer to their replacement. Giving outputs without `speakers` leaves the samples unplayed, for another program to play.
- The forest's birdsong is a little quieter, and its woodpecker louder (by 6 dB), so `quirks` can be heard over a busy forest.

### Fixed

- The sample player and SoundFont synth no longer drift behind: they rendered audio faster than it was played, so the backlog grew by most of a second every second (sounds lagged further behind the telemetry the longer it ran, and memory grew with it). The audio device now paces them, and a sound is heard about a tenth of a second after it happens (it was half a second at best).
- A MIDI file no longer drifts out of time over a long session: each event's time was rounded down to a whole MIDI tick, and the errors added up.
- A theme with both samples and note sounds can now play them together through `--soundfont`; it used to stop with "oto: context is already created". The sample player and the synth now share one mix.

### Security

- Built with Go 1.27.2 rather than 1.24.2, which fixes the 36 Go standard-library vulnerabilities `govulncheck` found reachable (in the HTTPS client the live sources use, among others). Building from source now needs Go 1.27 or later; an older Go downloads it by itself.

## [0.2.0] - 2026-10-08

### Added

- Live MIDI output. `--midi-virtual NAME` creates a virtual MIDI port for a synth or DAW to play from (macOS and Linux), and `--midi-port NAME` sends to an existing port, which `soundscape midi-ports` lists. Building from source now needs a C++ compiler on macOS too.
- The `pentatonic` theme, which plays MIDI notes: a melody on `activity`, a bass line on `flow`, and clashing notes on `trouble`.
- `spread: true` on a probabilistic sound scatters each tick's events at random across the time until the next tick, instead of sounding them all together as the tick arrives. The bundled forest, market and road themes use it.
- Licensed under the GNU General Public License version 3. The bundled recordings keep their own licenses, listed in `ATTRIBUTION.md`.

## [0.1.0] - 2026-10-07

### Added

- Data sources:
    - `simulate` — a built-in, slowly cycling simulation, for developing themes with no data at all.
    - `wikipedia` — Wikimedia's public recent-changes stream: live edits, page creations and log actions, optionally limited to particular wikis with `--wikipedia-wikis`.
    - `prometheus` — PromQL queries polled from a Prometheus server.
    - `fastly` — Fastly's real-time analytics API.
- Mappings (`mappings/*.yaml`, chosen with `--aliases`) that bind a source's metrics to a theme's inputs, with smoothing and normalisation, so any theme plays from any source.
- Three themes, built from real public-domain and CC0 recordings:
    - `forest-glade` — birdsong, a river from trickle to torrent, splashes and a woodpecker.
    - `farmers-market` — a crowd from murmur to bustle, chatter, dropped bottles and an accordion.
    - `busy-road` — traffic from a quiet street to a highway, motorbikes, car horns and tyre screeches.
- Output through a built-in WAV sample player, an optional SoundFont synth (`--soundfont`), or a Standard MIDI File (`--midi-out`).
- Poisson-scheduled events, so a sound's rate is an expected number of events per second.
- Hot reloading of the theme and mapping files while running.
- `soundscape validate`, which checks a theme and, with `--aliases`, the mapping it will be played with.
- `soundscape version`.
- Prebuilt releases for Linux x86-64 and macOS on Apple silicon.

### Known limitations

- There is no live MIDI device output yet, only MIDI files.
- On Linux, audio goes through ALSA, so `libasound2` must be installed.

[Unreleased]: https://github.com/simonwistow/soundscape/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/simonwistow/soundscape/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/simonwistow/soundscape/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/simonwistow/soundscape/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/simonwistow/soundscape/releases/tag/v0.1.0
