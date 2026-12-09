package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// perPage is how many runs each call asks for: enough to see what is
// queued, running and finished since the last poll.
const perPage = 50

// queued are the statuses of a run waiting to start.
var queued = map[string]bool{"queued": true, "requested": true, "waiting": true, "pending": true}

// workflow is whether a workflow's builds on a watched branch are red.
type workflow struct {
	repo string // lower-case full name
	red  bool
	// since is when the oldest of the failed runs in a row was created.
	since time.Time
	// latest is when the run that decided red was created, so an older
	// run reported late can't overrule it.
	latest time.Time
	// touched is when a webhook last changed it.
	touched time.Time
}

// pollResult is one poll's picture of the watched repos.
type pollResult struct {
	// active is the runs queued or in progress, by id.
	active map[int64]string
	// completed is the newest runs that have finished, on any branch.
	completed []run
	// workflows is each workflow on a watched branch, by workflowKey.
	workflows map[string]workflow
	began     time.Time // when the poll's first call was made
}

func workflowKey(repo string, id int64) string {
	return strings.ToLower(repo) + "#" + strconv.FormatInt(id, 10)
}

// callError says which call of a poll failed, and what to do about the
// usual reasons.
type callError struct {
	repo, path string
	err        error
}

func (e *callError) Error() string {
	var apiErr *APIError
	if errors.As(e.err, &apiErr) && !apiErr.RateLimited {
		switch apiErr.Status {
		case http.StatusUnauthorized:
			return fmt.Sprintf("GET %s: token rejected; use a fine-grained token with Actions: read on the repos", e.path)
		case http.StatusNotFound:
			return fmt.Sprintf("GET %s: not found; GitHub answers 404 for a private repo the token can't see, so check %s is spelt right and the token can read it (an organisation may need to approve fine-grained tokens)", e.path, e.repo)
		case http.StatusForbidden:
			return fmt.Sprintf("GET %s: forbidden; the token needs Actions: read on %s (an organisation may need to approve fine-grained tokens)", e.path, e.repo)
		}
	}
	return fmt.Sprintf("GET %s: %v", e.path, e.err)
}

func (e *callError) Unwrap() error { return e.err }

// poll makes one poll's calls, two per repo, one after another as GitHub
// asks. It's all or nothing: any failure is returned and the partial
// picture dropped.
func (c *Client) poll(ctx context.Context, repos []Repo) (pollResult, error) {
	r := pollResult{active: map[int64]string{}, workflows: map[string]workflow{}}
	for _, repo := range repos {
		path := "/repos/" + repo.FullName() + "/actions/runs"
		all, err := c.runs(ctx, repo, url.Values{"per_page": {strconv.Itoa(perPage)}, "exclude_pull_requests": {"true"}})
		if err != nil {
			return pollResult{}, &callError{repo.FullName(), path, err}
		}
		for _, run := range all {
			switch {
			case queued[run.Status]:
				r.active[run.ID] = "queued"
			case run.Status == "in_progress":
				r.active[run.ID] = "in_progress"
			case run.Status == "completed":
				r.completed = append(r.completed, run)
			}
		}

		done, err := c.runs(ctx, repo, url.Values{
			"branch": {repo.Branch}, "status": {"completed"},
			"per_page": {strconv.Itoa(perPage)}, "exclude_pull_requests": {"true"},
		})
		if err != nil {
			return pollResult{}, &callError{repo.FullName(), path, err}
		}
		for id, w := range redness(repo.FullName(), done) {
			r.workflows[workflowKey(repo.FullName(), id)] = w
		}
	}
	return r, nil
}

// failed says whether a conclusion turns a branch red, and passed
// whether it turns it green. Any other conclusion, such as cancelled or
// skipped, says nothing either way.
func failed(conclusion string) bool {
	return conclusion == "failure" || conclusion == "timed_out" || conclusion == "startup_failure"
}

func passed(conclusion string) bool { return conclusion == "success" }

// redness works out each workflow's state from a branch's completed
// runs, newest first, leaving out pull requests from forks. Only the page is seen, so a workflow red for more
// than a page of runs seems red for less time than it has been.
func redness(repo string, runs []run) map[int64]workflow {
	out := map[int64]workflow{}
	over := map[int64]bool{} // the run of failures has ended
	for _, r := range runs {
		if over[r.WorkflowID] || !r.builds(repo) || (!failed(r.Conclusion) && !passed(r.Conclusion)) {
			continue
		}
		w, seen := out[r.WorkflowID]
		switch {
		case !seen && passed(r.Conclusion):
			out[r.WorkflowID] = workflow{repo: strings.ToLower(repo), latest: r.CreatedAt}
			over[r.WorkflowID] = true
		case !seen:
			out[r.WorkflowID] = workflow{repo: strings.ToLower(repo), red: true, since: r.CreatedAt, latest: r.CreatedAt}
		case passed(r.Conclusion):
			over[r.WorkflowID] = true
		default:
			w.since = r.CreatedAt
			out[r.WorkflowID] = w
		}
	}
	return out
}
