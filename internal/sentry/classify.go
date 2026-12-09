package sentry

import (
	"regexp"
	"strconv"
)

// An error event's title can say more than its level does. These rules
// read it, each with one regexp. They are independent, so one title can
// count in more than one class. They are fitted to titles seen in real
// organisations, and are only heuristics.

// upstreamRetries matches a call to another service that a client gave
// up on after retrying, such as "WebService EmailLogin failed after 3
// attempts". It adds 1 to upstream_failures and the number of attempts to
// upstream_attempts, so a theme can sound once for each try.
var upstreamRetries = regexp.MustCompile(`(?i)failed after ([0-9]+) attempts?`)

// timeouts matches anything that timed out: "Operation timed out",
// "GatewayTimeout", "ConnectTimeoutError". It adds 1 to timeouts.
var timeouts = regexp.MustCompile(`(?i)timed out|timeout`)

// scheduledCommand matches Laravel's report of a scheduled command that
// failed, such as "Scheduled command [...] failed with exit code [1]". It
// adds 1 to cron_failures, as a cron monitor's failed check-in does.
var scheduledCommand = regexp.MustCompile(`(?i)scheduled command .* failed with exit code`)

// maxAttempts bounds upstream_attempts per event, so one odd title can't
// flood a theme.
const maxAttempts = 20

// classify returns the counts an error event's title adds.
func classify(title string) map[string]float64 {
	out := map[string]float64{}
	if m := upstreamRetries.FindStringSubmatch(title); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n > maxAttempts {
			n = maxAttempts // too many digits for an int
		}
		out["upstream_failures"]++
		out["upstream_attempts"] += float64(max(n, 1))
	}
	if timeouts.MatchString(title) {
		out["timeouts"]++
	}
	if scheduledCommand.MatchString(title) {
		out["cron_failures"]++
	}
	return out
}
