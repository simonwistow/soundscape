package stream

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

// TestMain keeps the stream's log lines out of the test output.
func TestMain(m *testing.M) {
	log.SetOutput(io.Discard)
	os.Exit(m.Run())
}

// tone is n frames of a 440 Hz tone on the left and 660 Hz on the right.
func tone(n int) []float32 {
	out := make([]float32, n*2)
	for i := range n {
		t := float64(i) / 44100
		out[2*i] = float32(0.5 * math.Sin(2*math.Pi*440*t))
		out[2*i+1] = float32(0.5 * math.Sin(2*math.Pi*660*t))
	}
	return out
}

// writeTone writes seconds of tone to s in the mixer's blocks.
func writeTone(t *testing.T, s *Stream, seconds float64) {
	t.Helper()
	in := tone(int(seconds * 44100))
	for i := 0; i < len(in); i += 512 * 2 {
		if err := s.Write(in[i:min(i+512*2, len(in))]); err != nil {
			t.Fatal(err)
		}
	}
}

func newStream(t *testing.T) *Stream {
	t.Helper()
	s, err := New("127.0.0.1:0", 44100, 128)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// response is what a raw client read back: the status line, the headers
// as sent (keys lower-cased), and the rest of the connection.
type response struct {
	conn   net.Conn
	status string
	header map[string]string
	body   *bufio.Reader
}

// request sends a request by hand and reads the response's head, so the
// test sees the bytes on the wire rather than what net/http makes of them.
func request(t *testing.T, s *Stream, method, path string, extra ...string) response {
	t.Helper()
	conn, err := net.Dial("tcp", s.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	req := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\n", method, path, s.Addr())
	for _, h := range extra {
		req += h + "\r\n"
	}
	if _, err := io.WriteString(conn, req+"\r\n"); err != nil {
		t.Fatal(err)
	}

	r := response{conn: conn, header: map[string]string{}, body: bufio.NewReader(conn)}
	line, err := r.body.ReadString('\n')
	if err != nil {
		t.Fatalf("%s %s: reading the status: %v", method, path, err)
	}
	r.status = strings.TrimSpace(line)
	for {
		line, err := r.body.ReadString('\n')
		if err != nil {
			t.Fatalf("%s %s: reading the headers: %v", method, path, err)
		}
		line = strings.TrimSpace(line)
		if line == "" {
			break
		}
		k, v, _ := strings.Cut(line, ":")
		r.header[strings.ToLower(k)] = strings.TrimSpace(v)
	}
	return r
}

func TestStreamHeaders(t *testing.T) {
	s := newStream(t)
	r := request(t, s, "GET", "/stream.mp3", "Icy-MetaData: 1", "Range: bytes=0-")
	if r.status != "HTTP/1.1 200 OK" {
		t.Errorf("status %q, want HTTP/1.1 200 OK", r.status)
	}
	for k, want := range map[string]string{
		"content-type": "audio/mpeg",
		"icy-name":     "soundscape",
		"connection":   "close",
	} {
		if got := r.header[k]; got != want {
			t.Errorf("%s: %q, want %q", k, got, want)
		}
	}
	for _, k := range []string{"transfer-encoding", "content-length", "icy-metaint"} {
		if v, ok := r.header[k]; ok {
			t.Errorf("sent %s: %s", k, v)
		}
	}
}

// isFrameStart reports whether b starts with an MPEG-1 Layer III frame
// header.
func isFrameStart(b []byte) bool {
	return len(b) >= 2 && b[0] == 0xFF && b[1] == 0xFB
}

func TestStreamSendsMP3(t *testing.T) {
	s := newStream(t)
	r := request(t, s, "GET", "/stream.mp3")
	writeTone(t, s, 1)

	// Half a second at 128 kbps.
	buf := make([]byte, 128*1000/8/2)
	if _, err := io.ReadFull(r.body, buf); err != nil {
		t.Fatalf("reading the stream: %v", err)
	}
	if !isFrameStart(buf) {
		t.Errorf("the stream starts % x, not with a frame header", buf[:4])
	}
}

func TestTwoListeners(t *testing.T) {
	s := newStream(t)
	a := request(t, s, "GET", "/stream.mp3")
	b := request(t, s, "GET", "/stream.mp3")
	writeTone(t, s, 1)
	for i, r := range []response{a, b} {
		buf := make([]byte, 1000)
		if _, err := io.ReadFull(r.body, buf); err != nil {
			t.Fatalf("listener %d: %v", i, err)
		}
		if !isFrameStart(buf) {
			t.Errorf("listener %d's stream starts % x", i, buf[:4])
		}
	}
}

// A listener that joins mid-stream starts at a frame, not part-way
// through one.
func TestLateListenerStartsAtAFrame(t *testing.T) {
	s := newStream(t)
	writeTone(t, s, 0.5)
	r := request(t, s, "GET", "/stream.mp3")
	writeTone(t, s, 0.5)
	buf := make([]byte, 1000)
	if _, err := io.ReadFull(r.body, buf); err != nil {
		t.Fatal(err)
	}
	if !isFrameStart(buf) {
		t.Errorf("the stream starts % x, not with a frame header", buf[:4])
	}
}

func TestOtherPaths(t *testing.T) {
	s := newStream(t)
	for _, tc := range []struct{ method, path, want string }{
		{"GET", "/x", "404"},
		{"POST", "/stream.mp3", "405"},
		{"HEAD", "/stream.mp3", "200"},
	} {
		r := request(t, s, tc.method, tc.path)
		if !strings.Contains(r.status, " "+tc.want+" ") {
			t.Errorf("%s %s: %q, want %s", tc.method, tc.path, r.status, tc.want)
		}
	}

	// HEAD sends no body: the connection closes straight after the head.
	r := request(t, s, "HEAD", "/stream.mp3")
	writeTone(t, s, 0.5)
	if b, err := io.ReadAll(r.body); err != nil || len(b) != 0 {
		t.Errorf("HEAD's body: %d bytes, %v", len(b), err)
	}
}

func TestFullQueueDropsListener(t *testing.T) {
	s := newStream(t)
	c, err := s.addClient("test", 2)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	writeTone(t, s, 50*512/44100.0)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Write took %v with a listener that never reads", d)
	}

	// The full listener's queue is closed: it drains, then ends.
	timeout := time.After(time.Second)
drain:
	for {
		select {
		case _, ok := <-c.ch:
			if !ok {
				break drain
			}
		case <-timeout:
			t.Fatal("the full listener's queue is still open")
		}
	}
	s.mu.Lock()
	n := len(s.clients)
	s.mu.Unlock()
	if n != 0 {
		t.Errorf("%d listeners, want the full one dropped", n)
	}
}

func TestCloseEndsListeners(t *testing.T) {
	s := newStream(t)
	r := request(t, s, "GET", "/stream.mp3")
	writeTone(t, s, 0.2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r.conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := io.ReadAll(r.body); err != nil {
		t.Errorf("reading to the end after Close: %v", err)
	}
	if err := s.Write(tone(512)); err == nil {
		t.Error("Write after Close = nil, want an error")
	}
	if err := s.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if s.ctx.Err() == nil {
		t.Error("the stream's context is still live after Close")
	}
}

// listeners is how many listeners the stream has.
func listeners(s *Stream) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.clients)
}

// waitFor polls until cond holds, or fails after d.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTooManyListeners(t *testing.T) {
	s := newStream(t)
	s.maxClients = 2
	a := request(t, s, "GET", "/stream.mp3")
	request(t, s, "GET", "/stream.mp3")
	if r := request(t, s, "GET", "/stream.mp3"); !strings.Contains(r.status, " 503 ") {
		t.Errorf("a third listener got %q, want 503", r.status)
	}

	a.conn.Close()
	waitFor(t, 2*time.Second, "the first listener to go", func() bool { return listeners(s) == 1 })
	if r := request(t, s, "GET", "/stream.mp3"); !strings.Contains(r.status, " 200 ") {
		t.Errorf("a listener after one left got %q, want 200", r.status)
	}
}

func TestStalledWriteTimesOut(t *testing.T) {
	s := newStream(t)
	s.writeTimeout = 100 * time.Millisecond
	request(t, s, "GET", "/stream.mp3") // and never read

	// Big chunks, sent straight to the listener, fill the socket's
	// buffers until a write stalls.
	chunk := make([]byte, 1<<20)
	copy(chunk, s.header[:])
	waitFor(t, 2*time.Second, "the stalled listener to be dropped", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		for c := range s.clients {
			select {
			case c.ch <- chunk:
			default:
			}
		}
		return len(s.clients) == 0
	})
}
