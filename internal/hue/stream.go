package hue

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"log"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pion/dtls/v3"
	"github.com/simonwistow/soundscape/internal/lights"
)

func init() {
	lights.Register("hue-entertainment", func(specs []lights.FixtureSpec) (lights.Driver, error) {
		creds, err := LoadCredentials()
		if err != nil {
			return nil, err
		}
		c, err := NewClient(creds)
		if err != nil {
			return nil, err
		}
		return openStream(context.Background(), c, specs, streamPort)
	})
}

const (
	// streamPort is the bridge's entertainment streaming port.
	streamPort = 2100
	// streamRate is how often the stream is sent. The bridge passes on
	// about 25 updates a second to the lights; sending twice that rides
	// over lost packets, and keeps the stream alive (the bridge ends it
	// after 10 s of silence).
	streamRate = 20 * time.Millisecond
)

// streamDriver streams colours to an entertainment area: the bridge takes
// its lights over until the stream stops, and they go back to what they
// were showing.
type streamDriver struct {
	client   *Client
	config   EntertainmentConfig
	fixtures []lights.FixtureInfo
	channels map[string][]int // each fixture's channels, in pixel order
	gamuts   map[string]Gamut

	conn net.Conn

	mu    sync.Mutex
	state map[int]streamColor // by channel id

	done    chan struct{}
	stopped chan struct{}
}

type streamColor struct {
	xy         XY
	brightness float64
}

func openStream(ctx context.Context, c *Client, specs []lights.FixtureSpec, port int) (*streamDriver, error) {
	if c.creds.ClientKey == "" {
		return nil, fmt.Errorf("no Hue client key for streaming: run soundscape hue-pair, or set HUE_CLIENT_KEY")
	}
	psk, err := hex.DecodeString(c.creds.ClientKey)
	if err != nil {
		return nil, fmt.Errorf("HUE_CLIENT_KEY isn't hex")
	}

	area := ""
	for _, s := range specs {
		a := s.Options["area"]
		if a == "" {
			return nil, fmt.Errorf("fixture %s: no area (an entertainment area's name; soundscape lights-list shows them)", s.Name)
		}
		if area != "" && !strings.EqualFold(a, area) {
			return nil, fmt.Errorf("fixture %s: area %q, but another fixture streams to %q: a bridge streams to one area at a time", s.Name, a, area)
		}
		area = a
	}

	configs, err := c.EntertainmentConfigs(ctx)
	if err != nil {
		return nil, err
	}
	var cfg *EntertainmentConfig
	var names []string
	for i := range configs {
		if configs[i].ID == area || strings.EqualFold(configs[i].Metadata.Name, area) {
			cfg = &configs[i]
		}
		names = append(names, configs[i].Metadata.Name)
	}
	if cfg == nil {
		return nil, fmt.Errorf("no entertainment area %q on the bridge (it has %s)", area, quoteAll(names))
	}

	d := &streamDriver{
		client:   c,
		config:   *cfg,
		channels: map[string][]int{},
		gamuts:   map[string]Gamut{},
		state:    map[int]streamColor{},
		done:     make(chan struct{}),
		stopped:  make(chan struct{}),
	}
	if err := d.mapChannels(ctx, specs); err != nil {
		return nil, err
	}

	if err := c.put(ctx, "entertainment_configuration", cfg.ID, map[string]any{"action": "start"}); err != nil {
		return nil, fmt.Errorf("starting %q: %w", cfg.Metadata.Name, err)
	}
	conn, err := dialStream(ctx, c.creds, psk, port)
	if err != nil {
		_ = c.put(context.Background(), "entertainment_configuration", cfg.ID, map[string]any{"action": "stop"})
		return nil, err
	}
	d.conn = conn
	log.Printf("lights: streaming to %q", cfg.Metadata.Name)
	go d.run()
	return d, nil
}

// mapChannels works out which of the area's channels each fixture is: the
// channels its light is in, or all of them.
func (d *streamDriver) mapChannels(ctx context.Context, specs []lights.FixtureSpec) error {
	var all []int
	for _, ch := range d.config.Channels {
		all = append(all, ch.ChannelID)
	}
	slices.Sort(all)

	var lightList []Light
	var ents []Entertainment
	for _, s := range specs {
		name := s.Options["light"]
		chans := all
		gamut := GamutC
		if name != "" {
			if lightList == nil {
				var err error
				if lightList, err = d.client.Lights(ctx); err != nil {
					return err
				}
				if ents, err = d.client.Entertainments(ctx); err != nil {
					return err
				}
			}
			l, err := findLight(lightList, name)
			if err != nil {
				return fmt.Errorf("fixture %s: %w", s.Name, err)
			}
			gamut = l.Gamut()
			// A light streams through its device's entertainment service.
			services := map[string]bool{}
			for _, e := range ents {
				if e.Owner.RID == l.Owner.RID {
					services[e.ID] = true
				}
			}
			chans = nil
			for _, ch := range d.config.Channels {
				for _, m := range ch.Members {
					if services[m.Service.RID] {
						chans = append(chans, ch.ChannelID)
						break
					}
				}
			}
			slices.Sort(chans)
			if len(chans) == 0 {
				return fmt.Errorf("fixture %s: %q isn't in entertainment area %q (add it in the Hue app)", s.Name, l.Metadata.Name, d.config.Metadata.Name)
			}
		}
		d.channels[s.Name] = chans
		d.gamuts[s.Name] = gamut
		for _, ch := range chans {
			d.state[ch] = streamColor{xy: whitePoint}
		}
		d.fixtures = append(d.fixtures, lights.FixtureInfo{
			Name: s.Name, Pixels: len(chans), Gamut: lights.GamutHueC,
		})
	}
	return nil
}

func dialStream(ctx context.Context, creds Credentials, psk []byte, port int) (net.Conn, error) {
	host := creds.Bridge
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	addr, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	conn, err := dtls.DialWithOptions("udp", addr,
		dtls.WithPSK(func([]byte) ([]byte, error) { return psk, nil }),
		dtls.WithPSKIdentityHint([]byte(creds.AppKey)),
		dtls.WithCipherSuites(dtls.TLS_PSK_WITH_AES_128_GCM_SHA256),
	)
	if err != nil {
		return nil, fmt.Errorf("hue: streaming: %w", err)
	}
	hctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := conn.HandshakeContext(hctx); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("hue: streaming handshake: %w (is HUE_CLIENT_KEY right?)", err)
	}
	return conn, nil
}

func (d *streamDriver) Fixtures() []lights.FixtureInfo { return d.fixtures }

// Apply sets the channels' colours for the next message out.
func (d *streamDriver) Apply(_ context.Context, f lights.Frame) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	for name, px := range f.Fixtures {
		chans := d.channels[name]
		for i, p := range px {
			if i >= len(chans) {
				break
			}
			d.state[chans[i]] = streamColor{xy: ToXY(p.Color, d.gamuts[name]), brightness: p.Brightness}
		}
	}
	return nil
}

func (d *streamDriver) run() {
	defer close(d.stopped)
	t := time.NewTicker(streamRate)
	defer t.Stop()
	var seq byte
	var lastErr time.Time
	for {
		select {
		case <-d.done:
			return
		case <-t.C:
		}
		d.mu.Lock()
		msg := encodeStream(seq, d.config.ID, d.state)
		d.mu.Unlock()
		seq++
		if _, err := d.conn.Write(msg); err != nil && time.Since(lastErr) > 30*time.Second {
			lastErr = time.Now()
			log.Printf("lights: streaming: %v", err)
		}
	}
}

// encodeStream builds a HueStream v2 message, colours as CIE xy and
// brightness:
//
//	"HueStream" 0x02 0x00 seq 0x00 0x00 colourspace(1=xy) 0x00
//	configuration id (36 ASCII bytes)
//	per channel: id, x, y, brightness (16 bits each, big-endian)
func encodeStream(seq byte, configID string, state map[int]streamColor) []byte {
	ids := make([]int, 0, len(state))
	for id := range state {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	msg := make([]byte, 0, 52+7*len(ids))
	msg = append(msg, "HueStream"...)
	msg = append(msg, 0x02, 0x00, seq, 0x00, 0x00, 0x01, 0x00)
	msg = append(msg, configID...)
	u16 := func(v float64) uint16 { return uint16(math.Round(math.Max(0, math.Min(1, v)) * 0xffff)) }
	for _, id := range ids {
		c := state[id]
		msg = append(msg, byte(id))
		msg = binary.BigEndian.AppendUint16(msg, u16(c.xy.X))
		msg = binary.BigEndian.AppendUint16(msg, u16(c.xy.Y))
		msg = binary.BigEndian.AppendUint16(msg, u16(c.brightness))
	}
	return msg
}

// Close ends the stream, and the area's lights go back to what they were
// showing before.
func (d *streamDriver) Close() error {
	select {
	case <-d.done:
		return nil
	default:
		close(d.done)
	}
	<-d.stopped
	_ = d.conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.client.put(ctx, "entertainment_configuration", d.config.ID, map[string]any{"action": "stop"}); err != nil {
		return err
	}
	log.Printf("lights: stopped streaming to %q", d.config.Metadata.Name)
	return nil
}
