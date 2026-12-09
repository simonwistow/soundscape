package github

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	maxWebhookBody = 1 << 20 // 1 MiB
	shutdownWait   = 2 * time.Second
)

// webhooks receives GitHub's workflow_run, workflow_job and check_suite
// webhooks. Each delivery must be signed with the secret, in
// X-Hub-Signature-256.
//
// A signed delivery is always answered 204, even when it's ignored, as
// one for a repo that isn't watched is.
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

// hookPayload is the part of a webhook the source uses.
type hookPayload struct {
	Action      string `json:"action"`
	WorkflowRun *run   `json:"workflow_run"`
	WorkflowJob *struct {
		ID         int64  `json:"id"`
		RunAttempt int    `json:"run_attempt"`
		Conclusion string `json:"conclusion"`
	} `json:"workflow_job"`
	CheckSuite *struct {
		ID         int64  `json:"id"`
		Conclusion string `json:"conclusion"`
		UpdatedAt  string `json:"updated_at"`
		App        struct {
			Slug string `json:"slug"`
		} `json:"app"`
	} `json:"check_suite"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

func (h *webhooks) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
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
	if !h.signed(r.Header.Get("X-Hub-Signature-256"), body) {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	now := h.now()
	h.st.received()
	defer w.WriteHeader(http.StatusNoContent)

	event := r.Header.Get("X-GitHub-Event")
	if !h.st.delivery(r.Header.Get("X-GitHub-Delivery"), now) {
		if h.verbose {
			log.Printf("github: ignoring a repeated delivery")
		}
		return
	}
	var p hookPayload
	if event == "ping" || json.Unmarshal(body, &p) != nil {
		return
	}
	repo := p.Repository.FullName
	if !h.st.watching(repo) {
		if h.verbose {
			log.Printf("github: ignoring %s from %s, which isn't watched", truncate(event, 40), truncate(repo, 100))
		}
		return
	}
	switch {
	case event == "workflow_run" && p.WorkflowRun != nil:
		h.st.workflowRun(p.Action, repo, *p.WorkflowRun, now)
	case event == "workflow_job" && p.WorkflowJob != nil:
		h.st.job(p.Action, p.WorkflowJob.ID, p.WorkflowJob.RunAttempt, p.WorkflowJob.Conclusion, now)
	case event == "check_suite" && p.CheckSuite != nil && p.Action == "completed":
		// Actions' own suites are its workflow runs, already counted.
		if p.CheckSuite.App.Slug != "github-actions" {
			h.st.suite(p.CheckSuite.ID, p.CheckSuite.UpdatedAt, p.CheckSuite.Conclusion, now)
		}
	default:
		return
	}
	if h.verbose {
		log.Printf("github: webhook %s %s from %s", truncate(event, 40), truncate(p.Action, 40), truncate(repo, 100))
	}
}

// signed reports whether sig is body's HMAC-SHA256 with the secret, as
// GitHub sends it: "sha256=" and the hex digest.
func (h *webhooks) signed(sig string, body []byte) bool {
	digest, ok := strings.CutPrefix(sig, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(digest)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, h.secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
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
			log.Printf("github: webhook server stopped: %v", err)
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
