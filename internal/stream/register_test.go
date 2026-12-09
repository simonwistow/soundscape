package stream

import (
	"bytes"
	"encoding/xml"
	"io"
	"log"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/simonwistow/soundscape/internal/output"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct {
		spec, addr string
		bitrate    int
		wantErr    string
	}{
		{"stream", ":8000", 256, ""},
		{"stream:9000", ":9000", 256, ""},
		{"stream:127.0.0.1:9000", "127.0.0.1:9000", 256, ""},
		{"stream:bitrate=192k", ":8000", 192, ""},
		{"stream:9000,bitrate=128", ":9000", 128, ""},
		{"stream:99999", "", 0, "port"},
		{"stream:abc", "", 0, "port"},
		{"stream:bitrate=200", "", 0, "isn't one of"},
		{"stream:bitrate=fast", "", 0, "isn't a number"},
	} {
		s, err := output.ParseSpec(tc.spec)
		if err != nil {
			t.Fatalf("%s: %v", tc.spec, err)
		}
		addr, bitrate, err := parse(s, 44100)
		switch {
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: %q, %d, %v; want an error mentioning %q", tc.spec, addr, bitrate, err, tc.wantErr)
		case tc.wantErr == "" && (err != nil || addr != tc.addr || bitrate != tc.bitrate):
			t.Errorf("%s: %q, %d, %v; want %q, %d", tc.spec, addr, bitrate, err, tc.addr, tc.bitrate)
		}
	}
}

// A stream plays in real time, so a run with one never renders faster.
func TestStreamIsNotOffline(t *testing.T) {
	s, err := output.ParseSpec("stream")
	if err != nil {
		t.Fatal(err)
	}
	if output.Offline([]output.Spec{s}) {
		t.Error("a stream is offline, want it played in real time")
	}
}

func TestSinkLogsURL(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(io.Discard) })

	k, ok := output.Lookup("stream")
	if !ok {
		t.Fatal("stream isn't registered")
	}
	s, err := output.ParseSpec("stream:127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sink, err := k.Sink(s, output.Env{SampleRate: 44100})
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()

	port := strconv.Itoa(sink.(*Stream).Addr().(*net.TCPAddr).Port)
	for _, want := range []string{
		"http://127.0.0.1:" + port + "/stream.mp3",
		"x-rincon-mp3radio://127.0.0.1:" + port + "/stream.mp3",
	} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("the log doesn't hold %s:\n%s", want, buf.String())
		}
	}
}

func TestParseSonos(t *testing.T) {
	for _, tc := range []struct{ spec, want, wantErr string }{
		{"stream", "", ""},
		{"stream:sonos=10.0.0.2", "10.0.0.2:1400", ""},
		{"stream:9000,sonos=10.0.0.2:1401", "10.0.0.2:1401", ""},
		{"stream:sonos=fd00::2", "[fd00::2]:1400", ""},
		{"stream:sonos=kitchen", "", "must be an IP"},
		{"stream:sonos=", "", "must be an IP"},
	} {
		s, err := output.ParseSpec(tc.spec)
		if err != nil {
			t.Fatalf("%s: %v", tc.spec, err)
		}
		got, err := parseSonos(s)
		switch {
		case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
			t.Errorf("%s: %q, %v; want an error mentioning %q", tc.spec, got, err, tc.wantErr)
		case tc.wantErr == "" && (err != nil || got != tc.want):
			t.Errorf("%s: %q, %v; want %q", tc.spec, got, err, tc.want)
		}
	}

	// Check catches it before anything opens.
	k, _ := output.Lookup("stream")
	s, err := output.ParseSpec("stream:sonos=kitchen")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Check(s, output.Env{SampleRate: 44100}); err == nil {
		t.Error("Check accepted sonos=kitchen")
	}
}

// With sonos=, the sink tells that speaker to play the stream, at the
// address it listens on.
func TestSinkTellsSonos(t *testing.T) {
	srv, calls := fakeSonos(t, nil)
	speaker := strings.TrimPrefix(srv.URL, "http://")
	k, _ := output.Lookup("stream")
	s, err := output.ParseSpec("stream:127.0.0.1:0,sonos=" + speaker)
	if err != nil {
		t.Fatal(err)
	}
	sink, err := k.Sink(s, output.Env{SampleRate: 44100})
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()

	waitFor(t, 5*time.Second, "SetAVTransportURI and Play", func() bool { return len(calls()) == 2 })
	var set struct {
		CurrentURI string `xml:"Body>SetAVTransportURI>CurrentURI"`
	}
	if err := xml.Unmarshal(calls()[0].body, &set); err != nil {
		t.Fatal(err)
	}
	port := sink.(*Stream).Addr().(*net.TCPAddr).Port
	if want := sonosURI("127.0.0.1", port); set.CurrentURI != want {
		t.Errorf("CurrentURI %q, want %q", set.CurrentURI, want)
	}
}

// A host name binds the stream to the address it names, so the URL has to
// carry that address, not some other interface's.
func TestSinkAdvertisesTheBoundAddress(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(io.Discard) })

	k, _ := output.Lookup("stream")
	s, err := output.ParseSpec("stream:localhost:0")
	if err != nil {
		t.Fatal(err)
	}
	sink, err := k.Sink(s, output.Env{SampleRate: 44100})
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()

	bound := sink.(*Stream).Addr().(*net.TCPAddr)
	if want := streamURL(bound.IP.String(), bound.Port); !strings.Contains(buf.String(), want) {
		t.Errorf("the log doesn't hold %s:\n%s", want, buf.String())
	}
}
