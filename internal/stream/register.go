package stream

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/simonwistow/soundscape/internal/mp3"
	"github.com/simonwistow/soundscape/internal/output"
	"github.com/simonwistow/soundscape/internal/spec"
)

// DefaultAddr is where a stream listens unless --output stream says: on
// every interface, as the player has to reach it over the LAN.
const DefaultAddr = ":8000"

func init() {
	output.Register(output.Kind{
		Kind: spec.Kind{
			Name: "stream", Target: "ADDR", OptionalTarget: true, Options: []string{"bitrate", "sonos"},
			Help: "serve the mix as an MP3 stream on the LAN, for Sonos or any internet-radio player; ADDR is a port or host:port (default :8000); sonos=IP tells that speaker to play it; bitrate in kbps (default 256)",
		},
		Check: func(s output.Spec, env output.Env) error {
			if _, _, err := parse(s, env.SampleRate); err != nil {
				return err
			}
			_, err := parseSonos(s)
			return err
		},
		Sink: func(s output.Spec, env output.Env) (output.Sink, error) {
			addr, bitrate, err := parse(s, env.SampleRate)
			if err != nil {
				return nil, err
			}
			speaker, err := parseSonos(s)
			if err != nil {
				return nil, err
			}
			speakerHost, _, _ := net.SplitHostPort(speaker)
			st, err := New(addr, env.SampleRate, bitrate)
			if err != nil {
				return nil, fmt.Errorf("--output stream: %w", err)
			}
			// The address the stream is bound to, not the one --output
			// gives: a host name binds just the address it resolves to.
			bound := st.Addr().(*net.TCPAddr)
			host, err := advertiseHost(bound.IP.String(), speakerHost, upAddrs)
			if err != nil {
				st.Close()
				return nil, fmt.Errorf("--output stream: %w", err)
			}
			port := bound.Port
			log.Printf("streaming at %s (for Sonos: %s)", streamURL(host, port), sonosURI(host, port))
			if speaker != "" {
				go tellSonos(st.ctx, speaker, sonosURI(host, port))
			}
			return st, nil
		},
		Once: true,
	})
}

// parse works out the address to listen on, and the bitrate.
func parse(s output.Spec, sampleRate int) (addr string, bitrate int, err error) {
	fail := func(format string, args ...any) (string, int, error) {
		return "", 0, fmt.Errorf("--output %s: %s", s, fmt.Sprintf(format, args...))
	}

	addr = s.Target
	switch {
	case addr == "":
		addr = DefaultAddr
	case !strings.Contains(addr, ":"):
		addr = ":" + addr // a bare port
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fail("%q isn't a port or host:port", s.Target)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
		return fail("port %q isn't a number from 0 to 65535", port)
	}

	bitrate = mp3.DefaultBitrate
	if b, ok := s.Options["bitrate"]; ok {
		bitrate, err = strconv.Atoi(strings.TrimSuffix(strings.ToLower(b), "k"))
		if err != nil {
			return fail("bitrate %q isn't a number of kbps", b)
		}
	}
	if err := mp3.Check(sampleRate, bitrate); err != nil {
		return fail("%v", err)
	}
	return addr, bitrate, nil
}

// parseSonos works out the speaker sonos= names, as IP:PORT, or "" for
// none.
func parseSonos(s output.Spec) (string, error) {
	v, ok := s.Options["sonos"]
	if !ok {
		return "", nil
	}
	host, port, err := net.SplitHostPort(v)
	if err != nil {
		host, port = v, "1400"
	}
	if net.ParseIP(host) == nil {
		return "", fmt.Errorf("--output %s: sonos=%s must be an IP address, which the Sonos app shows in the system's About page", s, v)
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("--output %s: sonos port %q isn't a number from 1 to 65535", s, port)
	}
	return net.JoinHostPort(host, port), nil
}

// tellSonos asks the speaker at addr to play uri, and logs how it went.
// The stream plays on either way, for a player to be given by hand.
func tellSonos(ctx context.Context, addr, uri string) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	host, _, _ := net.SplitHostPort(addr)
	if err := playOnSonos(ctx, http.DefaultClient, "http://"+addr, uri, "soundscape"); err != nil {
		log.Printf("sonos %s: %v", host, err)
		return
	}
	log.Printf("sonos %s: playing the stream", host)
}
