package hue

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/simonwistow/soundscape/internal/lights"
)

const (
	configID  = "7c2633d4-28d8-4a1d-8268-9f9e313d0eb6"
	clientKey = "00112233445566778899aabbccddeeff"
)

// fakeBridge serves enough of CLIP v2 for the drivers, and records the
// commands it gets.
type fakeBridge struct {
	*httptest.Server
	mu     sync.Mutex
	puts   []put
	status int // if set, every request fails with it
}

type put struct {
	Path string
	Body map[string]any
}

func newFakeBridge(t *testing.T) *fakeBridge {
	b := &fakeBridge{}
	resources := map[string]string{
		"light": `[
			{"id":"L1","owner":{"rid":"D1","rtype":"device"},"metadata":{"name":"Study Hue Lamp"},
			 "on":{"on":true},"dimming":{"brightness":80,"min_dim_level":0.5},
			 "color":{"xy":{"x":0.6,"y":0.3},"gamut":{"red":{"x":0.6915,"y":0.3083},"green":{"x":0.17,"y":0.7},"blue":{"x":0.1532,"y":0.0475}},"gamut_type":"C"},
			 "gradient":{"points_capable":5,"mode_values":["interpolated_palette","segmented_palette"]}},
			{"id":"L2","owner":{"rid":"D2","rtype":"device"},"metadata":{"name":"Study"},"on":{"on":false},
			 "dimming":{"brightness":50,"min_dim_level":2}},
			{"id":"L3","owner":{"rid":"D3","rtype":"device"},"metadata":{"name":"Hall"},"on":{"on":false}},
			{"id":"L4","owner":{"rid":"D4","rtype":"device"},"metadata":{"name":"Strip"},"on":{"on":false},
			 "color":{"xy":{"x":0.6,"y":0.3}},"gradient":{"points_capable":5,"mode_values":["interpolated_palette"]}}]`,
		"entertainment": `[{"id":"E1","owner":{"rid":"D1","rtype":"device"}},{"id":"E2","owner":{"rid":"D2","rtype":"device"}}]`,
		"entertainment_configuration": `[{"id":"` + configID + `","metadata":{"name":"Study Entertainment"},"status":"inactive",
			"channels":[
				{"channel_id":2,"members":[{"service":{"rid":"E1","rtype":"entertainment"},"index":5}]},
				{"channel_id":0,"members":[{"service":{"rid":"E1","rtype":"entertainment"},"index":0}]},
				{"channel_id":1,"members":[{"service":{"rid":"E1","rtype":"entertainment"},"index":2}]},
				{"channel_id":3,"members":[{"service":{"rid":"E2","rtype":"entertainment"},"index":0}]}]}]`,
	}
	b.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("hue-application-key") != "app-key" {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"errors":[{"description":"unauthorized user"}],"data":[]}`)
			return
		}
		b.mu.Lock()
		status := b.status
		b.mu.Unlock()
		if status != 0 {
			w.WriteHeader(status)
			io.WriteString(w, `{"errors":[{"description":"nope"}],"data":[]}`)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/clip/v2/resource/")
		switch r.Method {
		case http.MethodGet:
			data, ok := resources[rest]
			if !ok {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, `{"errors":[],"data":`+data+`}`)
		case http.MethodPut:
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			b.mu.Lock()
			b.puts = append(b.puts, put{rest, body})
			b.mu.Unlock()
			io.WriteString(w, `{"errors":[],"data":[]}`)
		}
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *fakeBridge) host() string { return strings.TrimPrefix(b.URL, "https://") }

func (b *fakeBridge) client(t *testing.T) *Client {
	t.Helper()
	c, err := NewClient(Credentials{Bridge: b.host(), AppKey: "app-key", ClientKey: clientKey, CertSHA256: Fingerprint(b.Certificate().Raw)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// waitPuts waits for at least n commands and returns them.
func (b *fakeBridge) waitPuts(t *testing.T, n int) []put {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		b.mu.Lock()
		got := append([]put(nil), b.puts...)
		b.mu.Unlock()
		if len(got) >= n {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("bridge got fewer than %d commands", n)
	return nil
}

func spec(name string, opts map[string]string) lights.FixtureSpec {
	return lights.FixtureSpec{Name: name, Options: opts}
}

func TestToXY(t *testing.T) {
	white := ToXY(lights.RGB{R: 1, G: 1, B: 1}, GamutC)
	if math.Abs(white.X-0.3127) > 0.001 || math.Abs(white.Y-0.329) > 0.001 {
		t.Errorf("white = %v, want D65 (0.3127, 0.3290)", white)
	}
	if black := ToXY(lights.RGB{}, GamutC); black != whitePoint {
		t.Errorf("black = %v, want the white point", black)
	}
	red := ToXY(lights.RGB{R: 1}, GamutC)
	if math.Abs(red.X-0.64) > 0.001 || math.Abs(red.Y-0.33) > 0.001 {
		t.Errorf("sRGB red = %v, want (0.64, 0.33), inside gamut C", red)
	}
}

func TestGamutClampsOutsidePoints(t *testing.T) {
	// A narrow gamut that sRGB red is outside of.
	narrow := Gamut{XY{0.5, 0.35}, XY{0.3, 0.5}, XY{0.2, 0.15}}
	got := ToXY(lights.RGB{R: 1}, narrow)
	if !narrow.contains(XY{got.X - 1e-9, got.Y}) && !narrow.contains(got) {
		t.Errorf("clamped red %v is outside the gamut", got)
	}
	if math.Hypot(got.X-0.5, got.Y-0.35) > 0.05 {
		t.Errorf("clamped red %v should be near the gamut's red corner", got)
	}
}

func TestRESTSendsFadingCommands(t *testing.T) {
	b := newFakeBridge(t)
	d, err := openREST(context.Background(), b.client(t), []lights.FixtureSpec{
		spec("signe", map[string]string{"light": "study hue lamp"}),
		spec("bulb", map[string]string{"light": "L2", "interval": "5s"}),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	fi := d.Fixtures()
	if fi[0].MaxRate != 2*time.Second || !fi[0].NativeFade || fi[1].MaxRate != 5*time.Second || fi[1].Gamut != lights.GamutWhite {
		t.Errorf("fixtures = %+v", fi)
	}

	red, _ := lights.ParseColor("#ff0000")
	_ = d.Apply(context.Background(), lights.Frame{Fixtures: map[string][]lights.Pixel{
		"signe": {{Color: red, Brightness: 0.25}},
		"bulb":  {{Color: red, Brightness: 0.001}},
	}})
	puts := b.waitPuts(t, 2)
	byPath := map[string]map[string]any{}
	for _, p := range puts {
		byPath[p.Path] = p.Body
	}
	signe := byPath["light/L1"]
	if signe == nil {
		t.Fatalf("no command for the Signe: %v", puts)
	}
	if got := signe["dimming"].(map[string]any)["brightness"]; got != 25.0 {
		t.Errorf("brightness = %v, want 25", got)
	}
	if got := signe["dynamics"].(map[string]any)["duration"]; got != 2000.0 {
		t.Errorf("fade = %v ms, want 2000", got)
	}
	xy := signe["color"].(map[string]any)["xy"].(map[string]any)
	if math.Abs(xy["x"].(float64)-0.64) > 0.001 {
		t.Errorf("xy = %v, want red's", xy)
	}
	if on := signe["on"].(map[string]any)["on"]; on != true {
		t.Errorf("on = %v", on)
	}
	bulb := byPath["light/L2"]
	if on := bulb["on"].(map[string]any)["on"]; on != false || bulb["dimming"] != nil {
		t.Errorf("a light at no brightness got %v, want it turned off", bulb)
	}
	if got := bulb["dynamics"].(map[string]any)["duration"]; got != 5000.0 {
		t.Errorf("bulb fade = %v ms, want its 5s interval", got)
	}
}

// A gradient light shows the fixture's pixels as points along it, at the
// brightest one's brightness.
func TestRESTGradient(t *testing.T) {
	b := newFakeBridge(t)
	s := spec("signe", map[string]string{"light": "Study Hue Lamp", "gradient": "true"})
	s.Pixels = 3
	d, err := openREST(context.Background(), b.client(t), []lights.FixtureSpec{s})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if n := d.Fixtures()[0].Pixels; n != 3 {
		t.Errorf("pixels = %d, want the lights file's 3", n)
	}
	red, _ := lights.ParseColor("#ff0000")
	blue, _ := lights.ParseColor("#0000ff")
	_ = d.Apply(context.Background(), lights.Frame{Fixtures: map[string][]lights.Pixel{
		"signe": {{Color: red, Brightness: 0.2}, {Color: red, Brightness: 0.6}, {Color: blue, Brightness: 0.1}},
	}})
	cmd := b.waitPuts(t, 1)[0].Body
	if _, ok := cmd["color"]; ok {
		t.Error("a gradient command set one colour too, which would replace the gradient")
	}
	if got := cmd["dimming"].(map[string]any)["brightness"]; got != 60.0 {
		t.Errorf("brightness = %v, want the brightest point's 60", got)
	}
	points := cmd["gradient"].(map[string]any)["points"].([]any)
	if len(points) != 3 {
		t.Fatalf("points = %v, want 3", points)
	}
	x := func(i int) float64 {
		return points[i].(map[string]any)["color"].(map[string]any)["xy"].(map[string]any)["x"].(float64)
	}
	if x(0) < 0.6 || x(2) > 0.2 {
		t.Errorf("points' x = %v, %v; want red then blue", x(0), x(2))
	}
	if got := cmd["gradient"].(map[string]any)["mode"]; got != "interpolated_palette" {
		t.Errorf("gradient: true sent mode %v, want interpolated_palette (blend)", got)
	}
}

// gradient: bands gives each pixel a stretch of its own, and blend fades
// between them; a mode the light doesn't list is refused.
func TestRESTGradientModes(t *testing.T) {
	for opt, want := range map[string]string{"blend": "interpolated_palette", "bands": "segmented_palette"} {
		b := newFakeBridge(t)
		d, err := openREST(context.Background(), b.client(t), []lights.FixtureSpec{
			spec("signe", map[string]string{"light": "L1", "gradient": opt}),
		})
		if err != nil {
			t.Fatal(err)
		}
		red, _ := lights.ParseColor("#ff0000")
		_ = d.Apply(context.Background(), lights.Frame{Fixtures: map[string][]lights.Pixel{
			"signe": {{Color: red, Brightness: 1}, {Color: red, Brightness: 1}},
		}})
		if got := b.waitPuts(t, 1)[0].Body["gradient"].(map[string]any)["mode"]; got != want {
			t.Errorf("gradient: %s sent mode %v, want %s", opt, got, want)
		}
		d.Close()
	}
	b := newFakeBridge(t)
	for _, tc := range []struct{ light, opt, want string }{
		{"L1", "stripes", "should be blend, bands"},
		{"Strip", "bands", `"Strip" can't show a gradient as bands`},
	} {
		_, err := openREST(context.Background(), b.client(t), []lights.FixtureSpec{
			spec("x", map[string]string{"light": tc.light, "gradient": tc.opt}),
		})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s with gradient: %s: err = %v, want it to mention %q", tc.light, tc.opt, err, tc.want)
		}
	}
}

func TestRESTGradientNeedsAGradientLight(t *testing.T) {
	b := newFakeBridge(t)
	_, err := openREST(context.Background(), b.client(t), []lights.FixtureSpec{
		spec("bulb", map[string]string{"light": "Study", "gradient": "true"}),
	})
	if err == nil || !strings.Contains(err.Error(), "can't show a gradient") {
		t.Errorf("err = %v", err)
	}
	// Without gradient, a gradient light takes one colour, as before.
	d, err := openREST(context.Background(), b.client(t), []lights.FixtureSpec{spec("signe", map[string]string{"light": "L1"})})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if n := d.Fixtures()[0].Pixels; n != 1 {
		t.Errorf("pixels = %d without gradient, want 1", n)
	}
}

func TestRESTKeepsTheMinimumDimLevel(t *testing.T) {
	cmd := restCommand([]lights.Pixel{{Brightness: 0.01}}, &restTarget{
		light: Light{Dimming: &struct {
			Brightness  float64 `json:"brightness"`
			MinDimLevel float64 `json:"min_dim_level"`
		}{MinDimLevel: 2}},
		interval: time.Second,
	})
	if got := cmd["dimming"].(map[string]any)["brightness"]; got != 2.0 {
		t.Errorf("brightness = %v, want the light's minimum 2", got)
	}
	if _, ok := cmd["color"]; ok {
		t.Error("a white light got a colour")
	}
}

func TestRESTErrors(t *testing.T) {
	b := newFakeBridge(t)
	_, err := openREST(context.Background(), b.client(t), []lights.FixtureSpec{spec("x", map[string]string{"light": "Garage"})})
	if err == nil || !strings.Contains(err.Error(), `no light "Garage"`) || !strings.Contains(err.Error(), `"Study Hue Lamp"`) {
		t.Errorf("unknown light: %v", err)
	}
	_, err = openREST(context.Background(), b.client(t), []lights.FixtureSpec{spec("x", nil)})
	if err == nil || !strings.Contains(err.Error(), "no light") {
		t.Errorf("no light option: %v", err)
	}
	_, err = openREST(context.Background(), b.client(t), []lights.FixtureSpec{spec("x", map[string]string{"light": "Study", "interval": "10ms"})})
	if err == nil || !strings.Contains(err.Error(), "interval") {
		t.Errorf("too short an interval: %v", err)
	}

	bad, _ := NewClient(Credentials{Bridge: b.host(), AppKey: "wrong"})
	_, err = bad.Lights(context.Background())
	if err == nil || !strings.Contains(err.Error(), "hue pair") {
		t.Errorf("wrong key: %v", err)
	}
}

func TestCertificatePin(t *testing.T) {
	b := newFakeBridge(t)
	c, _ := NewClient(Credentials{Bridge: b.host(), AppKey: "app-key", CertSHA256: strings.Repeat("ab", 32)})
	if _, err := c.Lights(context.Background()); err == nil || !strings.Contains(err.Error(), "doesn't match") {
		t.Errorf("wrong pin: %v", err)
	}
	if _, err := b.client(t).Lights(context.Background()); err != nil {
		t.Errorf("right pin: %v", err)
	}
	fp, err := BridgeFingerprint(context.Background(), b.host())
	if err != nil || fp != Fingerprint(b.Certificate().Raw) {
		t.Errorf("BridgeFingerprint = %s, %v", fp, err)
	}
}

func TestEncodeStream(t *testing.T) {
	msg := encodeStream(7, configID, map[int]streamColor{
		1: {xy: XY{0.5, 0.25}, brightness: 1},
		0: {xy: XY{0, 1}, brightness: 0},
	})
	if string(msg[:9]) != "HueStream" || msg[9] != 2 || msg[10] != 0 || msg[11] != 7 || msg[14] != 1 {
		t.Fatalf("header = % x", msg[:16])
	}
	if string(msg[16:52]) != configID {
		t.Errorf("config id = %q", msg[16:52])
	}
	if len(msg) != 52+2*7 {
		t.Fatalf("length %d, want %d", len(msg), 52+14)
	}
	ch := msg[52:]
	if ch[0] != 0 || ch[7] != 1 {
		t.Errorf("channels not in order: %d, %d", ch[0], ch[7])
	}
	u16 := func(b []byte) uint16 { return binary.BigEndian.Uint16(b) }
	if u16(ch[3:]) != 0xffff || u16(ch[5:]) != 0 {
		t.Errorf("channel 0 y, brightness = %x, %x", u16(ch[3:]), u16(ch[5:]))
	}
	if u16(ch[8:]) != 0x8000 || u16(ch[10:]) != 0x4000 || u16(ch[12:]) != 0xffff {
		t.Errorf("channel 1 = %x %x %x", u16(ch[8:]), u16(ch[10:]), u16(ch[12:]))
	}
}

// streamServer is a DTLS PSK endpoint standing in for the bridge's
// streaming port, which hands over the messages it gets.
func streamServer(t *testing.T) (int, <-chan []byte, <-chan string) {
	t.Helper()
	psk, _ := hex.DecodeString(clientKey)
	identities := make(chan string, 1)
	ln, err := dtls.ListenWithOptions("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)},
		dtls.WithPSK(func(identity []byte) ([]byte, error) {
			select {
			case identities <- string(identity):
			default:
			}
			return psk, nil
		}),
		dtls.WithCipherSuites(dtls.TLS_PSK_WITH_AES_128_GCM_SHA256),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	msgs := make(chan []byte, 1000)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 2048)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				return
			}
			select {
			case msgs <- append([]byte(nil), buf[:n]...):
			default:
			}
		}
	}()
	return ln.Addr().(*net.UDPAddr).Port, msgs, identities
}

func TestStreamToALightsChannels(t *testing.T) {
	b := newFakeBridge(t)
	port, msgs, identities := streamServer(t)
	d, err := openStream(context.Background(), b.client(t), []lights.FixtureSpec{
		spec("signe", map[string]string{"area": "study entertainment", "light": "Study Hue Lamp"}),
	}, port)
	if err != nil {
		t.Fatal(err)
	}
	if got := <-identities; got != "app-key" {
		t.Errorf("PSK identity = %q, want the application key", got)
	}
	if fi := d.Fixtures(); len(fi) != 1 || fi[0].Pixels != 3 {
		t.Errorf("fixtures = %+v, want the Signe's 3 channels as pixels", fi)
	}
	if p := b.waitPuts(t, 1)[0]; p.Path != "entertainment_configuration/"+configID || p.Body["action"] != "start" {
		t.Errorf("first command = %+v, want the area started", p)
	}

	red, _ := lights.ParseColor("#ff0000")
	_ = d.Apply(context.Background(), lights.Frame{Fixtures: map[string][]lights.Pixel{
		"signe": {{Color: red, Brightness: 1}, {Color: red, Brightness: 0.5}, {Color: red, Brightness: 0}},
	}})
	var msg []byte
	deadline := time.After(3 * time.Second)
	for msg == nil {
		select {
		case m := <-msgs:
			// The stream starts before the frame; wait for one carrying it.
			if len(m) == 52+3*7 && binary.BigEndian.Uint16(m[52+5:]) == 0xffff {
				msg = m
			}
		case <-deadline:
			t.Fatal("no stream message with the frame")
		}
	}
	if string(msg[16:52]) != configID {
		t.Errorf("message for %q", msg[16:52])
	}
	for i, wantBri := range []uint16{0xffff, 0x8000, 0} {
		ch := msg[52+7*i:]
		if int(ch[0]) != i {
			t.Errorf("pixel %d went to channel %d", i, ch[0])
		}
		if got := binary.BigEndian.Uint16(ch[5:]); got != wantBri {
			t.Errorf("channel %d brightness %x, want %x", i, got, wantBri)
		}
		if x := float64(binary.BigEndian.Uint16(ch[1:])) / 0xffff; math.Abs(x-0.64) > 0.001 {
			t.Errorf("channel %d x = %v, want red's 0.64", i, x)
		}
	}

	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	puts := b.waitPuts(t, 2)
	if last := puts[len(puts)-1]; last.Body["action"] != "stop" {
		t.Errorf("last command = %+v, want the area stopped", last)
	}
}

func TestStreamErrors(t *testing.T) {
	b := newFakeBridge(t)
	cases := map[string]struct {
		specs []lights.FixtureSpec
		want  string
	}{
		"no area":      {[]lights.FixtureSpec{spec("x", nil)}, "no area"},
		"unknown area": {[]lights.FixtureSpec{spec("x", map[string]string{"area": "Lounge"})}, `no entertainment area "Lounge"`},
		"two areas": {[]lights.FixtureSpec{
			spec("x", map[string]string{"area": "Study Entertainment"}),
			spec("y", map[string]string{"area": "Lounge"}),
		}, "one area at a time"},
		"light not in area": {[]lights.FixtureSpec{spec("x", map[string]string{"area": "Study Entertainment", "light": "Hall"})}, "isn't in entertainment area"},
	}
	for name, c := range cases {
		_, err := openStream(context.Background(), b.client(t), c.specs, 1)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want it to mention %q", name, err, c.want)
		}
	}
	b.mu.Lock()
	n := len(b.puts)
	b.mu.Unlock()
	if n != 0 {
		t.Errorf("a refused config still started streaming (%d commands)", n)
	}
}

func TestCredentialsFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets", "credentials")
	t.Setenv("HUE_CREDENTIALS", path)
	t.Setenv("HUE_APP_KEY", "")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# mine\nHUE_BRIDGE=10.0.0.2\nOTHER=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveCredentials(path, map[string]string{"HUE_BRIDGE": "10.0.0.3", "HUE_APP_KEY": "k"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "# mine\nHUE_BRIDGE=10.0.0.3\nOTHER=x\nHUE_APP_KEY=k\n" {
		t.Errorf("file = %q", b)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	c, err := LoadCredentials()
	if err != nil || c.Bridge != "10.0.0.3" || c.AppKey != "k" {
		t.Errorf("LoadCredentials = %+v, %v", c, err)
	}
	if err := os.WriteFile(path, []byte("HUE_BRIDGE = \"10.0.0.4\"\n  HUE_APP_KEY='k2'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, _ := LoadCredentials(); c.Bridge != "10.0.0.4" || c.AppKey != "k2" {
		t.Errorf("spaces and quotes: got bridge %q, key %q", c.Bridge, c.AppKey)
	}
	t.Setenv("HUE_BRIDGE", "10.0.0.9")
	if c, _ := LoadCredentials(); c.Bridge != "10.0.0.9" {
		t.Errorf("the environment didn't override the file: %q", c.Bridge)
	}
}
