package betterstack

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"time"
)

const (
	maxWebhookBody = 256 << 10 // 256 KiB
	shutdownWait   = 2 * time.Second
)

// webhooks receives Better Stack's incident webhooks. They aren't signed,
// so each delivery must carry the shared secret, either in the
// X-Soundscape-Secret header or as the Basic auth password.
//
// A valid delivery is always answered 204, even when it's ignored:
// Better Stack pauses an integration that is refused too often.
type webhooks struct {
	secret  []byte
	st      *state
	now     func() time.Time
	verbose bool
}

func newWebhooks(secret string, st *state, now func() time.Time, verbose bool) *webhooks {
	if now == nil {
		now = time.Now
	}
	return &webhooks{secret: []byte(secret), st: st, now: now, verbose: verbose}
}

// hookPayload is the part of an incident webhook the source uses.
type hookPayload struct {
	Event string `json:"event"`
	Data  item   `json:"data"`
}

// fromStatus names the event when a payload has no event field.
var fromStatus = map[string]string{
	"Started":      "started",
	"Acknowledged": "acknowledged",
	"Resolved":     "resolved",
}

var hookEvents = map[string]bool{"started": true, "acknowledged": true, "resolved": true, "reopened": true}

func (h *webhooks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		return
	}
	if !h.authorised(r) {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWebhookBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, http.StatusText(http.StatusRequestEntityTooLarge), http.StatusRequestEntityTooLarge)
			return
		}
		// A broken connection: there's no one to answer.
		return
	}
	h.st.received()

	var p hookPayload
	if json.Unmarshal(body, &p) != nil {
		if h.verbose {
			log.Printf("betterstack: ignoring a webhook that isn't a JSON object")
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	event, id := p.Event, p.Data.id()
	if event == "" {
		event = fromStatus[p.Data.Attributes.Status]
	}
	if !hookEvents[event] || id == "" {
		if h.verbose {
			log.Printf("betterstack: ignoring webhook event %q", truncate(p.Event, 40))
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	h.st.webhook(event, id, h.now())
	if h.verbose {
		log.Printf("betterstack: webhook %s, incident %s", event, truncate(id, 40))
	}
	w.WriteHeader(http.StatusNoContent)
}

// authorised reports whether r carries the secret, in the header or as
// the Basic auth password (any username).
func (h *webhooks) authorised(r *http.Request) bool {
	ok := false
	if v := r.Header.Get("X-Soundscape-Secret"); v != "" {
		ok = subtle.ConstantTimeCompare([]byte(v), h.secret) == 1
	}
	if _, pw, has := r.BasicAuth(); has && pw != "" {
		ok = ok || subtle.ConstantTimeCompare([]byte(pw), h.secret) == 1
	}
	return ok
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// serve runs the webhook server on l until ctx is done, then shuts it
// down, waiting up to shutdownWait for deliveries in flight. It returns
// once the server has stopped.
func serve(ctx context.Context, l net.Listener, h http.Handler) {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("betterstack: webhook server stopped: %v", err)
		}
	}()
	<-ctx.Done()
	sctx, cancel := context.WithTimeout(context.Background(), shutdownWait)
	defer cancel()
	if srv.Shutdown(sctx) != nil {
		srv.Close()
	}
	<-done
}
