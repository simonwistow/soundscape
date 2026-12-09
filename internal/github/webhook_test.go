package github

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func sign(body string) string {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func testHooks() (*webhooks, *state) {
	st := newState()
	st.watch([]Repo{api})
	st.apply(result(nil), t0)
	return newWebhooks(testSecret, st, func() time.Time { return t0 }, false), st
}

var deliveries int

// deliver posts body as event, signed unless sig says otherwise, with a
// new delivery ID unless id is given.
func deliver(h http.Handler, event, body, sig, id string) *httptest.ResponseRecorder {
	if sig == "" {
		sig = sign(body)
	}
	if id == "" {
		deliveries++
		id = fmt.Sprintf("delivery-%d", deliveries)
	}
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-GitHub-Event", event)
	r.Header.Set("X-GitHub-Delivery", id)
	if sig != "none" {
		r.Header.Set("X-Hub-Signature-256", sig)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func mustDeliver(t *testing.T, h http.Handler, event, body string) {
	t.Helper()
	if w := deliver(h, event, body, "", ""); w.Code != http.StatusNoContent {
		t.Fatalf("delivering %s: %d", event, w.Code)
	}
}

func runHook(action, repo string, id int64, attempt int, branch, status, conclusion string, created time.Time) string {
	return forkRunHook(action, repo, repo, id, attempt, branch, status, conclusion, created)
}

// forkRunHook is runHook for a run whose commit came from head, such as
// a pull request from a fork.
func forkRunHook(action, repo, head string, id int64, attempt int, branch, status, conclusion string, created time.Time) string {
	c := "null"
	if conclusion != "" {
		c = fmt.Sprintf("%q", conclusion)
	}
	return fmt.Sprintf(`{"action":%q,"workflow_run":{"id":%d,"workflow_id":7,"name":"CI","head_branch":%q,"status":%q,"conclusion":%s,"run_attempt":%d,"created_at":%q,"head_repository":{"full_name":%q}},"repository":{"full_name":%q}}`,
		action, id, branch, status, c, attempt, created.Format(time.RFC3339), head, repo)
}

func jobHook(action, repo string, id int64, status, conclusion string) string {
	return fmt.Sprintf(`{"action":%q,"workflow_job":{"id":%d,"run_id":1,"run_attempt":1,"status":%q,"conclusion":%q,"head_branch":"main"},"repository":{"full_name":%q}}`,
		action, id, status, conclusion, repo)
}

func suiteHook(app, conclusion string, id int64) string {
	return fmt.Sprintf(`{"action":"completed","check_suite":{"id":%d,"conclusion":%q,"head_branch":"main","updated_at":"2026-12-01T11:59:00Z","app":{"slug":%q}},"repository":{"full_name":"acme/api"}}`,
		id, conclusion, app)
}

func TestWebhookSignatures(t *testing.T) {
	h, st := testHooks()
	body := runHook("completed", "acme/api", 1, 1, "main", "completed", "failure", ago(time.Minute))
	for name, sig := range map[string]string{
		"missing":   "none",
		"tampered":  sign(body + " "),
		"no prefix": strings.TrimPrefix(sign(body), "sha256="),
		"sha1":      "sha1=" + strings.TrimPrefix(sign(body), "sha256="),
		"not hex":   "sha256=zz",
	} {
		if w := deliver(h, "workflow_run", body, sig, ""); w.Code != http.StatusUnauthorized {
			t.Errorf("%s signature: %d, want 401", name, w.Code)
		}
	}
	if m := st.snapshot(t0, 1); m["runs_failed"] != 0 || m["webhooks_received"] != 0 {
		t.Errorf("refused deliveries counted: %v", m)
	}
	if w := deliver(h, "workflow_run", body, "", ""); w.Code != http.StatusNoContent {
		t.Errorf("signed delivery: %d, want 204", w.Code)
	}
	if m := st.snapshot(t0, 1); m["runs_failed"] != 1 || m["webhooks_received"] != 1 {
		t.Errorf("signed delivery: %v", m)
	}
}

func TestWebhookPing(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, "ping", `{"zen":"Keep it logically awesome.","hook_id":1}`)
	m := st.snapshot(t0, 1)
	for _, k := range []string{"runs_succeeded", "runs_failed", "jobs_started", "jobs_failed"} {
		if m[k] != 0 {
			t.Errorf("ping counted %s", k)
		}
	}
}

// A failed run on the watched branch counts at once and turns it red,
// and a poll that sees the same run later doesn't count it again or
// undo the red.
func TestWebhookRunFailureTurnsBranchRed(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, "workflow_run", runHook("requested", "acme/api", 5, 1, "main", "queued", "", ago(time.Minute)))
	if m := st.snapshot(t0, 1); m["runs_queued"] != 1 {
		t.Errorf("requested: queued %v, want 1", m["runs_queued"])
	}
	mustDeliver(t, h, "workflow_run", runHook("in_progress", "acme/api", 5, 1, "main", "in_progress", "", ago(time.Minute)))
	if m := st.snapshot(t0, 1); m["runs_queued"] != 0 || m["runs_in_progress"] != 1 {
		t.Errorf("in progress: %v", m)
	}
	mustDeliver(t, h, "workflow_run", runHook("completed", "acme/api", 5, 1, "main", "completed", "failure", ago(time.Minute)))
	m := st.snapshot(t0, 1)
	if m["runs_failed"] != 1 || m["branches_red"] != 1 || m["red_for_s"] != 60 || m["runs_in_progress"] != 0 {
		t.Errorf("completed failure: %v", m)
	}

	// A poll that began before the webhook still lists the run as in
	// progress, and knows nothing of the red.
	r := result(map[int64]string{5: "in_progress"})
	r.began = t0.Add(-time.Second)
	st.apply(r, t0)
	if m := st.snapshot(t0, 1); m["runs_in_progress"] != 0 || m["branches_red"] != 1 {
		t.Errorf("after an older poll: %v", m)
	}
	// The next poll sees it finished.
	r = result(nil, done(5, 1, "failure"))
	r.began = t0.Add(time.Second)
	r.workflows[workflowKey("acme/api", 7)] = workflow{repo: "acme/api", red: true, since: ago(time.Minute), latest: ago(time.Minute)}
	st.apply(r, t0.Add(2*time.Second))
	if m := st.snapshot(t0, 1); m["runs_failed"] != 0 || m["branches_red"] != 1 {
		t.Errorf("after a newer poll: %v", m)
	}

	// A success on the branch clears it, but an older run reported late
	// doesn't overrule it.
	mustDeliver(t, h, "workflow_run", runHook("completed", "acme/api", 6, 1, "main", "completed", "success", t0))
	mustDeliver(t, h, "workflow_run", runHook("completed", "acme/api", 4, 1, "main", "completed", "failure", ago(time.Hour)))
	if m := st.snapshot(t0, 1); m["branches_red"] != 0 || m["runs_succeeded"] != 1 || m["runs_failed"] != 1 {
		t.Errorf("after a success: %v", m)
	}

	// Another branch counts, but doesn't go red.
	mustDeliver(t, h, "workflow_run", runHook("completed", "acme/api", 8, 1, "feature", "completed", "failure", t0))
	if m := st.snapshot(t0, 1); m["branches_red"] != 0 || m["runs_failed"] != 1 {
		t.Errorf("a feature branch failure: %v", m)
	}
}

// A pull request from a fork's main counts as a run, but doesn't turn
// the repo's own main red.
func TestWebhookForkPullRequestDoesNotTurnBranchRed(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, "workflow_run", forkRunHook("completed", "acme/api", "someone/api", 5, 1, "main", "completed", "failure", ago(time.Minute)))
	if m := st.snapshot(t0, 1); m["runs_failed"] != 1 || m["branches_red"] != 0 {
		t.Errorf("a fork's failed run: %v", m)
	}
}

func TestWebhookDeliveryCountsOnce(t *testing.T) {
	h, st := testHooks()
	body := runHook("completed", "acme/api", 9, 1, "main", "completed", "success", t0)
	for range 3 {
		deliver(h, "workflow_run", body, "", "the-same-delivery")
	}
	// A poll can't recount it either.
	st.apply(result(nil, done(9, 1, "success")), t0)
	if m := st.snapshot(t0, 1); m["runs_succeeded"] != 1 {
		t.Errorf("runs_succeeded = %v, want 1", m["runs_succeeded"])
	}
	// The second attempt is news.
	mustDeliver(t, h, "workflow_run", runHook("completed", "acme/api", 9, 2, "main", "completed", "success", t0))
	if m := st.snapshot(t0, 1); m["runs_succeeded"] != 1 {
		t.Errorf("a re-run: runs_succeeded = %v, want 1", m["runs_succeeded"])
	}
}

func TestWebhookIgnoresOtherRepos(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, "workflow_run", runHook("completed", "acme/other", 1, 1, "main", "completed", "failure", t0))
	mustDeliver(t, h, "workflow_job", jobHook("in_progress", "acme/other", 1, "in_progress", ""))
	if m := st.snapshot(t0, 1); m["runs_failed"] != 0 || m["branches_red"] != 0 || m["jobs_started"] != 0 {
		t.Errorf("another repo counted: %v", m)
	}
	// Names are matched without regard to case, as GitHub does.
	mustDeliver(t, h, "workflow_run", runHook("completed", "ACME/API", 2, 1, "main", "completed", "failure", t0))
	if m := st.snapshot(t0, 1); m["runs_failed"] != 1 || m["branches_red"] != 1 {
		t.Errorf("ACME/API: %v", m)
	}
}

func TestWebhookJobs(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, "workflow_job", jobHook("queued", "acme/api", 1, "queued", ""))
	mustDeliver(t, h, "workflow_job", jobHook("in_progress", "acme/api", 1, "in_progress", ""))
	mustDeliver(t, h, "workflow_job", jobHook("in_progress", "acme/api", 1, "in_progress", ""))
	mustDeliver(t, h, "workflow_job", jobHook("in_progress", "acme/api", 2, "in_progress", ""))
	mustDeliver(t, h, "workflow_job", jobHook("completed", "acme/api", 1, "completed", "failure"))
	mustDeliver(t, h, "workflow_job", jobHook("completed", "acme/api", 2, "completed", "success"))
	if m := st.snapshot(t0, 2); m["jobs_started"] != 1 || m["jobs_failed"] != 0.5 {
		t.Errorf("jobs started %v, failed %v; want 1 and 0.5", m["jobs_started"], m["jobs_failed"])
	}
}

// Check suites count other CI apps' builds. Actions' own suites are
// left out, as its runs already count.
func TestWebhookCheckSuites(t *testing.T) {
	h, st := testHooks()
	mustDeliver(t, h, "check_suite", suiteHook("github-actions", "failure", 1))
	if m := st.snapshot(t0, 1); m["runs_failed"] != 0 {
		t.Errorf("an Actions suite counted: %v", m)
	}
	mustDeliver(t, h, "check_suite", suiteHook("circleci-checks", "failure", 2))
	mustDeliver(t, h, "check_suite", suiteHook("circleci-checks", "success", 3))
	if m := st.snapshot(t0, 1); m["runs_failed"] != 1 || m["runs_succeeded"] != 1 {
		t.Errorf("another app's suites: %v", m)
	}
}

func TestWebhookRefusals(t *testing.T) {
	h, _ := testHooks()
	big := `{"action":"completed","pad":"` + strings.Repeat("x", maxWebhookBody) + `"}`
	if w := deliver(h, "workflow_run", big, "", ""); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized: %d, want 413", w.Code)
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d, want 405", w.Code)
	}
	if w := deliver(h, "workflow_run", "not json", "", ""); w.Code != http.StatusNoContent {
		t.Errorf("bad JSON: %d, want 204", w.Code)
	}
}

// listen= serves webhooks alongside polling, on loopback here, and stops
// with the run.
func TestRunServesWebhooks(t *testing.T) {
	f, c := newFake(t)
	f.runs["acme/api"] = []fakeRun{}
	src := testSource(c, Repo{Owner: "acme", Name: "api"})
	src.Listen, src.Secret = "127.0.0.1:0", testSecret
	addrs := make(chan net.Addr, 1)
	src.listening = func(a net.Addr) { addrs <- a }

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var mu sync.Mutex
	failedSeen := false
	errc := make(chan error, 1)
	go func() {
		errc <- src.Run(ctx, func(_ int64, m map[string]float64) {
			mu.Lock()
			defer mu.Unlock()
			if m["runs_failed"] > 0 && m["branches_red"] == 1 {
				failedSeen = true
				cancel()
			}
		})
	}()
	var addr net.Addr
	select {
	case addr = <-addrs:
	case <-ctx.Done():
		t.Fatal("never listened")
	}
	body := runHook("completed", "acme/api", 1, 1, "main", "completed", "failure", time.Now())
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr.String()+"/hooks", bytes.NewBufferString(body))
	req.Header.Set("X-GitHub-Event", "workflow_run")
	req.Header.Set("X-GitHub-Delivery", "d1")
	req.Header.Set("X-Hub-Signature-256", sign(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Errorf("delivery: %d", resp.StatusCode)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !failedSeen {
		t.Error("the webhook's failure never reached a tick")
	}
	if _, err := net.DialTimeout("tcp", addr.String(), time.Second); err == nil {
		t.Error("the webhook server is still listening")
	}
}
