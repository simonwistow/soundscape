# Lights

`--output lights:FILE` drives coloured lights from the same telemetry as the soundscape, so a lamp
can drift from green to red as errors creep in while the forest's storm builds. Give it alongside
the speakers (or any other output) to have both:

    soundscape --source fastly --output speakers --output lights:lights/study.yaml

Add `preview=true` to show the lights on the console instead, with no hardware:

    soundscape --source simulate --output lights:lights/study.yaml,preview=true

Each line shows every fixture's colour, its brightness as a bar in that colour, and the numbers; a
`*` marks the fixtures that changed. Lights run in real time, except a preview, which can render
as fast as the other offline outputs.

Drivers so far: `console`, `hue` (Philips Hue, for slow ambient changes) and `hue-entertainment`
(Philips Hue's streaming API, fast enough to flash in time with sounds). LED strips (WLED) and an
Elgato Stream Deck may follow.

Two examples come with soundscape: `lights/study.yaml` turns a Hue lamp from green to red as
errors creep in, and `lights/study-pulse.yaml` flashes it with the forest's birds.

## Philips Hue

### Pairing

    soundscape hue-pair --bridge 192.168.1.20

prints a prompt to press the round link button on top of the bridge. Once you have, it saves the
bridge's address, its certificate's fingerprint and two keys to `secrets/credentials`, readable by
you alone. Every later connection checks the certificate against the saved fingerprint. The Hue
app shows the bridge's address under Settings > My Hue System. Keep the file out of version control.
`$HUE_CREDENTIALS` names another file, and `$HUE_BRIDGE`, `$HUE_APP_KEY`, `$HUE_CLIENT_KEY` and
`$HUE_CERT_SHA256` override what's in it. `hue-pair --pin` saves just the certificate's
fingerprint, for credentials made some other way.

    soundscape lights-list

lists the bridge's lights, rooms, zones and entertainment areas, with the names a lights file uses.

### `driver: hue`

```yaml
fixtures:
  lamp: { driver: hue, light: "Study Hue Lamp", interval: 2s }
```

`light` is a light's name or id. The lamp gets a new colour at most every `interval` (default
`2s`), and fades to it over that time by itself, so slow changes look smooth while the bridge,
which takes about ten light commands a second, has room to spare. A colour replaces a gradient
lamp's gradient. A white light takes just the brightness, and brightness 0 turns a light off.

### `driver: hue-entertainment`

```yaml
fixtures:
  lamp: { driver: hue-entertainment, area: "Study Entertainment", light: "Study Hue Lamp" }
```

Streams colours to an entertainment area (make one in the Hue app, under Settings > Entertainment
areas) about fifty times a second, over DTLS. This is what pulses need: a REST command takes too
long to land. `area` names the area. `light` picks a light in it, whose channels become the
fixture's pixels (a gradient lamp has several). Without `light`, the fixture is the whole area.
A bridge streams to one area at a time. While it streams, the area's lights ignore everything
else, the Hue app included. When soundscape stops, they go back to what they showed before.

## The lights file

```yaml
fixtures:
  signe: { driver: hue, light: "Study Hue Lamp", max_brightness: 0.8 }

palettes:
  health:   # green -> red first, then brighter
    - { at: 0.0, color: "#2ecc40", brightness: 0.25 }
    - { at: 0.5, color: "#ff4136", brightness: 0.25 }
    - { at: 1.0, color: "#ff4136", brightness: 1.0 }

bindings:
  - { fixture: signe, input: trouble, palette: health, rise: 60s, fall: 5m }

quiet: { from: "23:00", to: "07:00", max_brightness: 0.1 }
```

### Fixtures

A fixture is a light, or part of one, by a name the bindings use. `driver` says what drives it,
and `max_brightness` (0 to 1) caps how bright it ever gets. Every other key is for the driver: a
Hue light's `light` name, say.

### Palettes

A palette is a list of stops, `at` from 0 to 1 in increasing order, each with a `color`
(`#rrggbb`) and a `brightness` (0 to 1). A value between two stops blends them. Colours blend in
OKLCH, a space where equal steps look equally different. So green to red passes through yellow and
orange, rather than the dim brown a straight RGB fade gives. Below the first stop, or above the
last, a value takes that stop's colour.

### Bindings

Each binding drives one fixture from a channel:

| key | |
|---|---|
| `fixture` | the fixture it drives |
| `input` | a theme input (`activity`, `flow`, `trouble`, `quirks`, ...), a theme's `weather`, or any other input the mapping provides |
| `sound` | instead of an input: the input a theme sound follows (`birds`, `river`, ...) |
| `palette` | the palette to colour it from |
| `color` | instead of a palette: one colour, at a brightness that follows the value |
| `rise`, `fall` | how slowly the light follows its value up and down, on top of the mapping's smoothing, e.g. `60s`, `5m` |
| `mode` | `ambient`, the default, or `pulse` |
| `decay` | in pulse mode, how quickly a flash fades (default `400ms`) |

`rise` and `fall` are time constants, as for weather's `build` and `clear`. The light gets about
two thirds of the way to a new value after one, and nearly all the way after three. A slow `fall`
lets errors creep in and take longer to clear. With neither, a light follows its value tick by
tick. Binding to a weather input such as the forest's `storm` gives a slow life for free.

### Pulses

`mode: pulse` flashes a fixture with a sound's events instead of following an input: each note or
sample flashes as bright as it's loud (or that far along the palette), then fades with time
constant `decay`. A brighter flash isn't cut short by a quieter one that follows it. Looping
samples and cc sounds are levels, not events, so they don't flash. Pulses want
`hue-entertainment`. Other drivers show them only as fast as they update.

Sound takes longer to reach your ears than light takes to reach your eyes: the audio buffer adds
about a tenth of a second, and Bluetooth headphones more. So the lights file's top-level `delay`
holds pulses back to match:

```yaml
delay: 60ms
```

It reloads live, so it's quickest to tune by eye while the soundscape plays.

### Quiet hours

`quiet` caps every fixture's brightness between `from` and `to`, local time (`23:00` to `07:00`
spans midnight), so a lamp doesn't blind anyone at 3am.

### Sending less

A light only gets an update when the change would be visible (about a just-noticeable colour
difference, or 1% brightness), and no faster than its driver allows. A steady input sends
nothing at all.

## Checking a lights file

`soundscape validate --lights FILE THEME` checks a lights file against a theme. Add `--source` or
`--mappings` to include the mapping's inputs as well as the theme's own:

    soundscape validate --source fastly --lights lights/study.yaml forest

A running soundscape checks it too, and reloads it when it changes, as it does themes and
mappings. A broken edit is reported, and the lights carry on as they were.

## Adding a driver

A driver (`internal/lights`) implements

```go
type Driver interface {
    Fixtures() []FixtureInfo
    Apply(ctx context.Context, f Frame) error
    Close() error
}
```

and registers itself with `lights.Register("name", factory)`. The engine eases each fixture
towards its target and hands drivers frames of the fixtures that changed, as colour and brightness
per pixel. `FixtureInfo` tells the engine a fixture's pixel count, gamut, fastest update rate and
whether it fades between colours itself. `Apply` mustn't block for long: a driver for a slow device
keeps the latest frame and sends it at its own pace.
