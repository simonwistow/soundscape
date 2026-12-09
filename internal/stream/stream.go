// Package stream serves the mix as an endless MP3 stream over HTTP, as an
// internet radio station does, for Sonos or any player on the LAN.
package stream

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/simonwistow/soundscape/internal/mp3"
)

// Path is where the stream is served.
const Path = "/stream.mp3"

// Stream encodes the mix once and sends it to each listener. It's an
// audio.Sink. A listener that falls behind is dropped, so a slow one never
// holds up the mix.
type Stream struct {
	ln  net.Listener
	srv *http.Server
	enc *mp3.Encoder

	// header is the start of each of our frames' headers: MPEG-1 Layer
	// III, then the bitrate and sample rate. A new listener starts at the
	// first one.
	header [3]byte
	// queueLen is how many chunks a listener's queue holds: each is about
	// one frame.
	queueLen int
	// maxClients is how many can listen at once.
	maxClients int
	// writeTimeout is how long a write to a listener may take: one that
	// has stopped reading is dropped.
	writeTimeout time.Duration

	// ctx ends when the stream closes, for the work that goes with it,
	// such as telling a speaker to play it.
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	clients map[*client]struct{}
	closed  bool
}

// client is one listener, sent chunks of the stream on ch. Chunks are
// shared between listeners and mustn't be changed.
type client struct {
	addr string
	ch   chan []byte
}

// New listens on addr and serves the stream there. sampleRate and bitrate
// are the MP3's, as mp3.Check accepts.
func New(addr string, sampleRate, bitrate int) (*Stream, error) {
	if err := mp3.Check(sampleRate, bitrate); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Stream{
		ln:      ln,
		header:  frameHeader(sampleRate, bitrate),
		clients: map[*client]struct{}{},
		// About 8 s of audio.
		queueLen:     8 * sampleRate / mp3.FrameSamples,
		maxClients:   8,
		writeTimeout: 10 * time.Second,
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.enc, err = mp3.NewEncoder(fanout{s}, sampleRate, bitrate)
	if err != nil {
		ln.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc(Path, s.serve)
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go s.srv.Serve(ln)
	return s, nil
}

// frameHeader is the first three bytes of a frame's header, with the
// padding and private bits left clear: MPEG-1 Layer III without CRC, then
// the bitrate index and sample rate index.
func frameHeader(sampleRate, bitrate int) [3]byte {
	rate := map[int]byte{44100: 0, 48000: 1, 32000: 2}[sampleRate]
	return [3]byte{0xFF, 0xFB, byte(slices.Index(mp3.Bitrates, bitrate)+1)<<4 | rate<<2}
}

// Addr is the address the stream listens on.
func (s *Stream) Addr() net.Addr { return s.ln.Addr() }

// Write encodes interleaved stereo frames in [-1, 1] and sends them to
// every listener. It never waits for one.
func (s *Stream) Write(frames []float32) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return errors.New("the stream is closed")
	}
	return s.enc.Write(frames)
}

// fanout takes the encoder's output and sends it to each listener.
type fanout struct{ s *Stream }

func (f fanout) Write(p []byte) (int, error) {
	chunk := bytes.Clone(p)
	s := f.s
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.clients {
		select {
		case c.ch <- chunk:
		default:
			log.Printf("stream: dropping %s, which has fallen behind", c.addr)
			s.remove(c)
		}
	}
	return len(p), nil
}

// addClient adds a listener with a queue of capacity chunks.
func (s *Stream) addClient(addr string, capacity int) (*client, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("the stream is closed")
	}
	if len(s.clients) >= s.maxClients {
		return nil, errors.New("too many listeners")
	}
	c := &client{addr: addr, ch: make(chan []byte, capacity)}
	s.clients[c] = struct{}{}
	return c, nil
}

// remove takes a listener off the stream and closes its queue. s.mu must
// be held.
func (s *Stream) remove(c *client) {
	if _, ok := s.clients[c]; ok {
		delete(s.clients, c)
		close(c.ch)
	}
}

func (s *Stream) drop(c *client) {
	s.mu.Lock()
	s.remove(c)
	s.mu.Unlock()
}

// serve sends the stream to one listener until it goes away, falls
// behind, or the stream closes.
func (s *Stream) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != Path {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var c *client
	if r.Method == http.MethodGet {
		var err error
		if c, err = s.addClient(r.RemoteAddr, s.queueLen); err != nil {
			log.Printf("stream: turning %s away: %v", r.RemoteAddr, err)
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		defer s.drop(c)
		log.Printf("stream: %s is listening", r.RemoteAddr)
		defer log.Printf("stream: %s has gone", r.RemoteAddr)
	}

	// Like Icecast: no chunking and no length, and the connection closes
	// when the stream ends. Sonos is reported to mishandle chunked MP3.
	// There's no icy-metaint, as no metadata is sent.
	h := w.Header()
	h.Set("Content-Type", "audio/mpeg")
	h["icy-name"] = []string{"soundscape"}
	h.Set("Cache-Control", "no-cache")
	h.Set("Transfer-Encoding", "identity")
	h.Set("Connection", "close")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}

	rc := http.NewResponseController(w)
	w.WriteHeader(http.StatusOK)
	if err := rc.Flush(); err != nil {
		return
	}
	started := false
	for {
		select {
		case chunk, ok := <-c.ch:
			if !ok {
				return
			}
			if !started {
				// Shine holds back the end of each frame until the next,
				// so a chunk usually starts part-way through one.
				i := bytes.Index(chunk, s.header[:2])
				for i >= 0 && (i+2 >= len(chunk) || chunk[i+2]&0xFC != s.header[2]) {
					j := bytes.Index(chunk[i+1:], s.header[:2])
					if j < 0 {
						i = -1
						break
					}
					i += 1 + j
				}
				if i < 0 {
					continue
				}
				chunk, started = chunk[i:], true
			}
			// A listener that stops reading would hold this goroutine
			// for good.
			if err := rc.SetWriteDeadline(time.Now().Add(s.writeTimeout)); err != nil {
				return
			}
			if _, err := w.Write(chunk); err != nil {
				return
			}
			if err := rc.Flush(); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}

// Close ends every listener's stream and stops serving. It sends no more
// audio: a player stops when its stream ends.
func (s *Stream) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.cancel()
	for c := range s.clients {
		s.remove(c)
	}
	s.mu.Unlock()
	if err := s.srv.Close(); err != nil {
		return fmt.Errorf("closing the stream: %w", err)
	}
	return nil
}
