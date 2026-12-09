# Soundscape

A Go-based generative soundscape driven by live telemetry. Busy systems sound like a busy forest
(or market, or road): more traffic, more birdsong; more data flowing, a more turbulent river.

    data source (simulation, Fastly, Prometheus, Wikipedia edits, ...)
          |
          v
    mapping: source metrics -> named theme inputs (smoothing, normalisation to 0..1)
          |
          v
    theme engine: inputs -> abstract sound events (Poisson-scheduled)
          |
          +----> console output (text, no audio)
          |
          +----> WAV sample player -> speakers (self-contained, no extra files needed)
          |
          +----> SoundFont synth -> speakers (optional, needs an .sf2 file)
          |
          +----> MIDI -> a synth or DAW, live, and/or a .mid file (optional)
          |
          +----> lights: coloured lamps that drift with the inputs (optional, see LIGHTS.md)

Themes say what things sound like, and mappings say what data drives them, so any theme can be
played from any source. Both are YAML, not Go code.

## Quick start

Download a prebuilt release for Linux x86-64 or macOS on Apple silicon from the
[releases page](https://github.com/simonwistow/soundscape/releases), unpack it, and run
`./soundscape` from inside the unpacked directory (it finds `themes/` and `mappings/` there). The
Linux build needs Ubuntu 24.04 or later (glibc 2.39) and the ALSA library (`libasound2`, packaged
as `libasound2t64` on Ubuntu 24.04+).

Or build from source, with Go 1.27+ and a C and C++ compiler (on macOS, the Xcode command line
tools; on Linux, also the ALSA headers: `libasound2-dev`). The examples below use `go run`:

Run it. With no other options this plays the forest theme from a built-in simulation that
cycles slowly between quiet and busy:

    go run ./cmd/soundscape

Listen to Wikipedia being edited, live (no account needed):

    go run ./cmd/soundscape --source wikipedia

Try the other example themes:

    go run ./cmd/soundscape --source wikipedia --theme market
    go run ./cmd/soundscape --source wikipedia --theme road

The `pentatonic` theme plays MIDI notes rather than recordings, so it needs a synth to play them;
see [MIDI](#midi) below.

##  Rationale

For a long time I've been fascinated by the ways that humans (and other animals) can
get an extremely quick read of a situation and can often discern that something is wrong
without quite knowing why.

I first started thinking about when I read the MIT Press book "Sources of Power" by Gary Klein
and his work on intuition and decision making. Stories of experienced Fire Fighters "knowing"
that something was wrong even without obvious evidence and evacuating shortly before a building
collapse or how locals know when trouble is brewing in a city because of a change of mood but how
tourists, oblivious to the differences, blunder into riots or revolutions.

Soldiers are told, upon entering a stationary position, that they must remain absolutely still
and silent for several minutes. This waiting period allows their hearing to adjust to the "normal"
sounds of the environment (the baseline) so that variations stand out immediately.

I've done experiments where I've had a small number (3 or 4) of important metrics (e.g requests,
bandwidth and errors) on several TV screens around where developers sit. Most of the developers
said they didn't look at the screens but the number of outages and issues dropped dramatically.

Timelapse video though showed them subconsciously looking at the screens frequently, even if it was
only a quick glance in much the same way that players in sports often constantly scan around them,
probably without thinking about it, to mentally build a map of where team mates and opponents are.

I've tried experiments before back in the early 00s - using Alex McLean's [MIDI::Realtime](https://metacpan.org/pod/MIDI::Realtime)
Perl module to turn metrics into noise which, unfortunately, sounded like cacophonous screeching. But even
in the noise certain patterns could be heard - port knocking sounded like quick, staccato knocks for example.
Alex went on to much greater success with the [Live Coding](https://www.perl.com/pub/2004/08/31/livecode.html/)
and [TOPLAP](https://blog.toplap.org) movements.

20 years later this is another attempt - using a fake but real sounding environment to allow people
to subconsciously detect when things are going wrong. You're sitting in a NOC listening to tranquil
forest sounds and suddenly the rivers starts flowing faster. Or the birds stop chirping. Or you hear
a roll of thunder.

I am not a sound designer though so there are lots of improvements and refinements to be made.

## Data sources

`--source` says where the telemetry comes from, written like an output,
`kind[:target][,option=value]`. It also picks the mapping, the one named after it: `--source
wikipedia:wikis=enwiki` reads `mappings/wikipedia.yaml`. `--mappings` picks another, by name or
path, e.g. to play the Wikipedia mapping against simulated data with `--source simulate
--mappings wikipedia`.

| `--source`                          | Mapping                    | Needs |
|-------------------------------------|----------------------------|-------|
| `simulate`                          | `mappings/simulate.yaml`   | nothing |
| `wikipedia[:wikis=enwiki+dewiki]`   | `mappings/wikipedia.yaml`  | internet access; `wikis` limits it to some wikis |
| `prometheus[:URL][,interval=5s]`    | `mappings/prometheus.yaml` | a Prometheus server; URL defaults to `PROMETHEUS_URL`, else `http://localhost:9090`; it's polled every second unless `interval` says otherwise |
| `fastly[:service=SID]`              | `mappings/fastly.yaml`     | a token, from `--token` or `FASTLY_API_TOKEN`; the service defaults to `FASTLY_SERVICE_ID` |
| `sentry[:ORG][,project=a+b][,environment=e][,interval=30s][,listen=:8787][,url=URL]` | `mappings/sentry.yaml` | a token with `org:read`, from `--token` or `SENTRY_AUTH_TOKEN`; the organisation defaults to `SENTRY_ORG`; webhooks also need `SENTRY_CLIENT_SECRET`. See [Sentry](#sentry) |
| `betterstack[:interval=30s][,team=t123][,listen=:8788]` | `mappings/betterstack.yaml` | an Uptime API token, from `BETTERSTACK_API_TOKEN` or `--token`; `listen` also needs `BETTERSTACK_WEBHOOK_SECRET`; see [Better Stack](#better-stack) |
| `jira[:SITE][,projects=OPS+SUP][,interval=60s][,sla=...][,waiting=...][,listen=:8789][,url=URL]` | `mappings/jira.yaml` | an account's email in `JIRA_EMAIL` and an API token, from `JIRA_API_TOKEN` or `--token`; the site defaults to `JIRA_SITE`; `projects` or `JIRA_JQL`; `listen` also needs `JIRA_WEBHOOK_SECRET`; see [Jira](#jira) |
| `github[:OWNER],repos=a+b[,branch=main][,interval=30s][,listen=:8790][,url=URL]` | `mappings/github.yaml` | a token that can read Actions, from `GITHUB_TOKEN` or `--token`; `listen` also needs `GITHUB_WEBHOOK_SECRET`; see [GitHub Actions](#github-actions) |
| `file:PATH[,format=F][,loop=true][,speed=N]` | whichever fits its metrics, by `--mappings`; `apache` for an access log, `pcap` for a capture | a recording, a log or a capture; see [Replaying recordings](#replaying-recordings) |

With no `--source`, a configured `FASTLY_SERVICE_ID` selects `fastly`, and otherwise the
simulation is used.

* **simulate**: deterministic synthetic telemetry, for developing themes without any data.
* **wikipedia**: Wikimedia's public [recent-changes stream](https://stream.wikimedia.org/), with
  every edit, page creation and log action across Wikipedia and its sister projects, counted into
  per-second rates (`edits`, `new_pages`, `human_edits`, `bot_edits`, `bytes_changed`,
  `log_delete`, ...; see `internal/wikipedia`).
* **prometheus**: polls PromQL queries. Each input in the mapping gives a `query` that reduces to
  one number. The example mapping queries Prometheus's own HTTP metrics, so it works against a
  bare Prometheus. Copy it and point the queries at your own metrics.
* **fastly**: Fastly's real-time analytics API
  (`https://rt.fastly.com/v1/channel/<service_id>/ts/<timestamp>`), one-second records.
* **sentry**: an organisation's traffic, errors and latency from Sentry's events API, and, with
  `listen=`, its webhooks; see below.
* **betterstack**: Better Stack Uptime's monitors, heartbeats and incidents, polled from its REST
  API every 30 seconds, with optional incident webhooks for events as they happen; see below.
* **jira**: Jira Cloud and Jira Service Management issues created, moved, commented on, resolved
  and reopened, with SLA breaches and requests waiting, polled every minute, with optional
  webhooks or Automation rules for events as they happen; see below.
* **github**: GitHub Actions workflow runs in a list of repos, polled every 30 seconds, with
  optional webhooks for runs as they happen; see below.
* **file**: replays recorded telemetry; see below.

### Sentry

`--source sentry:ORG` polls Sentry's events API every 30 seconds (`interval=` changes it; 10s is
the least). It reads the newest complete one-minute bucket, so the sound runs a minute or two
behind. It needs an auth token with the `org:read` scope, from `--token` or
`SENTRY_AUTH_TOKEN`. The organisation can come from `SENTRY_ORG` instead of the target.

    SENTRY_AUTH_TOKEN=... go run ./cmd/soundscape --source sentry:my-org

The region defaults to the EU, `url=https://de.sentry.io`. A US organisation adds
`url=https://us.sentry.io`. `project=` and `environment=` narrow the polled values, with `+`
between several: `sentry:my-org,project=web+api,environment=production`. A project can be a slug
or a numeric id. A bad token, organisation or region stops soundscape at startup with Sentry's
reason. Later failures are logged, and the last values are held.

`listen=` adds webhooks, for issues, errors and alerts as they happen. Set it up like this:

1. In Sentry, go to Settings > Developer Settings > Custom Integrations and create an internal integration.
2. Give it the `org:read` scope (its token can also serve as `SENTRY_AUTH_TOKEN`).
3. Set its Webhook URL to a public URL ending in `/webhook`.
4. Turn on "Alert Action", and subscribe to the `issue` and `error` resources.
5. Copy its client secret into `SENTRY_CLIENT_SECRET`. Every delivery is checked against it, and
   an unsigned or wrongly signed one is turned away.
6. In each alert rule you want to hear, add the action "Send a notification via" the
   integration. Metric alert rules need it on each trigger.

From a laptop, a [cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/)
tunnel gives that public URL:

    cloudflared tunnel --url http://localhost:8787
    SENTRY_CLIENT_SECRET=... go run ./cmd/soundscape --source sentry:my-org,listen=:8787

The Webhook URL is then the tunnel's address plus `/webhook`. The receiver answers nothing else.

Webhooks are org-wide: `project=` and `environment=` filter only the polled values. Open metric
alerts are held in memory, so `alerts_critical` and `alerts_warning` start at 0 again after a
restart, until Sentry next sends each alert. An alert not heard of for six hours is dropped.

Sentry sends `error` webhooks only on a Business or Enterprise plan. Without them, every metric
below that comes from error events stays at 0. The issue webhooks and the polled values still work.

Uptime and cron monitors raise issues in Sentry's outage category. These count in
`uptime_failures`, `uptime_recoveries` and `cron_failures`, not in the `issues_` rates, so a
downtime isn't also heard as a new bug.

Some metrics read an error event's title. Each is one rule, and the rules are independent, so one
event can count in several:

* "failed after 3 attempts", as a client that retries another service might report, counts in
  `upstream_failures`, and its attempts in `upstream_attempts` (at most 20 an event).
* "timed out" or "timeout" anywhere counts in `timeouts`.
* "Scheduled command [...] failed with exit code [1]", as Laravel reports a failed scheduled
  task, counts in `cron_failures`.

They are heuristics, fitted to titles seen in real organisations.

After each good poll the source also reads the organisation's uptime and cron monitors, for
`uptime_down` and `crons_failing`. These need only `org:read`, not webhooks, and follow `project=`
and `environment=`. Sentry's uptime endpoint is still experimental, so both are best-effort: a
failure is logged once, the last value is held, and a value is left out until its first good poll.

The source's metrics are these. `mappings/sentry.yaml` uses `transactions`, `spans`, `errors`
and `issues_new` for the conventional inputs, and the webhook rates, alerts and monitor levels
for the forest's [production sounds](#production-sounds).

| Metric | From | Meaning |
|---|---|---|
| `transactions` | polling | transactions a second |
| `spans` | polling | spans a second |
| `errors` | polling | error events a second |
| `p95_ms` | polling | 95th percentile transaction duration, in milliseconds |
| `failure_rate` | polling | the share of transactions that failed, as Sentry gives it |
| `ingest_delay_s` | polling | how far behind Sentry says its ingestion is, in seconds |
| `stale_s` | polling | seconds since the newest complete bucket ended; it rises when polls fail or the data stops moving |
| `poll_age_s` | polling | seconds since the last good events poll; it says when the data has gone stale |
| `issues_new` | webhooks | new issues a second |
| `issues_regressed` | webhooks | resolved issues that came back, a second |
| `issues_escalating` | webhooks | issues marked as escalating, a second |
| `issues_resolved` | webhooks | issues resolved a second |
| `uptime_failures` | webhooks | uptime monitors that found a site down, or down again, a second |
| `uptime_recoveries` | webhooks | uptime monitors that found it up again, a second |
| `cron_failures` | webhooks | cron monitors that missed or failed a check-in, and failed scheduled commands, a second |
| `error_events` | webhooks | error events a second |
| `error_events_fatal`, `_error`, `_warning`, `_info`, `_debug` | webhooks | the same, by level |
| `error_events_unhandled` | webhooks | error events with an exception the app didn't catch, a second |
| `upstream_failures` | webhooks | error events for calls that failed after retries, a second |
| `upstream_attempts` | webhooks | the attempts those calls made, a second |
| `timeouts` | webhooks | error events that say something timed out, a second |
| `event_alerts` | webhooks | issue alerts fired a second |
| `alerts_critical` | webhooks | metric alerts open at critical |
| `alerts_warning` | webhooks | metric alerts open at warning |
| `uptime_down` | polling | uptime monitors that are on and failing now |
| `crons_failing` | polling | cron monitor environments in error now, leaving out disabled and muted ones |

The webhook rates are left out of a tick while they are 0. The two alert levels are sent on every
tick while webhooks are on.

### Better Stack

`--source betterstack` counts your Better Stack Uptime monitors and heartbeats by status, holds the
open incidents as levels, and turns incidents starting, being acknowledged, resolving and
reopening into per-second rates.

**Token.** It needs an Uptime (Incidents) API token, from `BETTERSTACK_API_TOKEN` or `--token`.
A team-scoped token is best. A global token that can reach several teams also needs `team=` with
the team's ID, such as `team=t123`, or the API refuses it.

**Options.**

* `interval`: how often to poll, such as `interval=1m`. The default is 30s, and it can't be under
  10s.
* `team`: the team's ID, for a global token.
* `listen`: an address for the webhook receiver, such as `listen=:8788`.
* `url`: the API's base URL, which defaults to `https://incidents.betterstack.com`.

For example:

    BETTERSTACK_API_TOKEN=... go run ./cmd/soundscape --source betterstack:interval=1m,team=t123

**Webhooks.** Polling sees an incident up to one interval late. With a webhook, it counts at once:

1. Choose a secret of 16 bytes or more, and set it in `BETTERSTACK_WEBHOOK_SECRET`. It's never
   taken from `--source`, because the source is logged at startup.
2. Run with `listen=`, such as `--source betterstack:listen=:8788`, and give that port a public
   HTTPS URL, through a tunnel or a reverse proxy.
3. In Better Stack, go to Incidents → Integrations → Outgoing webhooks, and add an Incident
   webhook. Set its URL to the tunnel's URL.
4. Better Stack doesn't sign webhooks, so send the secret with each one: add a custom header
   `X-Soundscape-Secret` set to the secret, or set Basic auth with any username and the secret as
   the password. A secret in the URL isn't accepted, because proxies log paths.
5. Turn off comment events, which soundscape ignores.

An incident counts once, whether the webhook or the poll sees it first. Every authenticated
delivery gets 204, even one soundscape ignores, so Better Stack never pauses the integration.

**Metrics.**

* Levels from the last poll: `monitors_total`, `monitors_up`, `monitors_down`,
  `monitors_validating`, `monitors_paused`, `monitors_pending`, `monitors_maintenance`, and the
  same for `heartbeats_`. A `_total` counts every monitor or heartbeat, whatever its status.
* Open incidents: `incidents_open`, `incidents_open_unacknowledged`,
  `incidents_open_acknowledged` and `incidents_open_validating`.
* Events per second: `incidents_started`, `incidents_acknowledged`, `incidents_resolved` and
  `incidents_reopened`. Incidents already open at startup aren't counted as started.
* Diagnostics: `stale_s` (seconds since the last good poll), `poll_failures` (failed polls in a
  row) and `webhooks_received` (authenticated deliveries per second).

The source waits for one good poll before its first tick. A rejected token, a missing permission
or team, or a wrong `url` ends the run with a hint. Any other failure, at startup or later, is
retried with backoff of up to five minutes, honouring `Retry-After`. Later failures keep the last
good values.

`mappings/betterstack.yaml` plays monitors up as `activity`, heartbeats up as `flow`, open
incidents as `trouble` and incidents starting as `quirks`. Its ranges are placeholders. With no
heartbeats, swap `flow` to `monitors_up`. It also binds the forest's
[production sounds](#production-sounds): outages, resolutions and the mood.

### Jira

`--source jira` plays Jira Cloud, Jira Service Management included. It turns issues being created,
moved, commented on, resolved and reopened into per-second rates. It also holds the requests
waiting for support, and the open issues that have breached an SLA, as levels.

**Credentials.** It uses Basic auth with an Atlassian account's email, from `JIRA_EMAIL`, and an
[API token](https://id.atlassian.com/manage-profile/security/api-tokens), from `JIRA_API_TOKEN`
or `--token`. The account only needs to browse the projects. The site comes from the target, such
as `jira:example.atlassian.net`, or from `JIRA_SITE`.

**Scope.** Every query is limited to `projects=`, project keys joined with `+`, such as
`projects=OPS+SUP`. For anything finer, set `JIRA_JQL` instead, such as
`project in (OPS, SUP) AND labels != noise`. Give one or the other. Jira refuses a search with no
bounds, so the JQL must name projects.

**Options.**

* `interval`: how often to poll, such as `interval=2m`. The default is 60s, and it can't be under
  15s. Without `listen=`, it can't be over 30m, as a poll looks back at most an hour.
* `sla`: the SLA fields whose breaches count, joined with `+`. The default is
  `sla=Time to resolution`. An empty `sla=` turns SLAs off.
* `waiting`: the status of requests waiting for your team. The default is
  `waiting=Waiting for support`. An empty `waiting=` turns it off.
* `listen`: an address for the webhook receiver, such as `listen=:8789`.
* `url`: the API's base URL, in place of the site, such as
  `url=https://api.atlassian.com/ex/jira/CLOUD_ID` for a scoped token.

For example:

    JIRA_EMAIL=me@example.com JIRA_API_TOKEN=... \
      go run ./cmd/soundscape --source jira:example.atlassian.net,projects=OPS+SUP

**Polling.** Each poll asks Jira for an approximate count of the requests waiting, and searches for
open issues whose latest SLA cycle has breached (`"Time to resolution" = breached()`). Without
`listen=`, it also searches for issues updated since the last good poll, plus one interval and a
minute to spare, but never more than the last hour, and reads their changes and comments. An issue with more changes or comments than the search
returns has the rest fetched. It uses the enhanced search API, `/rest/api/3/search/jql`, as the
old one has gone.

That's two or three requests a minute by default, well inside Jira's rate limits. A refused
request is retried with backoff of up to five minutes, never sooner than `Retry-After` says. A
rejected email or token, JQL Jira refuses, or a wrong site ends the run at startup with a hint.
JQL is refused when `sla=` names a field the projects don't have, or `waiting=` a status they
don't have, so a Jira Software project without Service Management needs `sla=,waiting=`. With
both empty, a poll that has nothing else to ask counts the projects' issues, so startup still
checks the setup.

**Webhooks.** Polling hears an event up to one interval late. Webhooks hear it at once. Jira Cloud
must reach soundscape, so give the `listen=` port a public HTTPS URL, through a tunnel or a
reverse proxy. Choose a secret of 16 bytes or more and set it in `JIRA_WEBHOOK_SECRET`. It's
never taken from `--source`, because the source is logged at startup. Then use one of these two.

* An admin webhook, if you're a Jira admin. In Jira's settings, go to System, then WebHooks, and
  create one. Set its URL to the tunnel's URL, set its Secret to the secret, and give it the same
  JQL as the source. Choose the events for an issue created and updated, and a comment created.
  Jira signs
  each delivery with the secret, in `X-Hub-Signature`, and soundscape checks it.
* Jira Automation rules, which a project admin can make. Make one rule for each event you want to
  hear, with a trigger such as "Work item created", "Work item transitioned" or "Work item
  commented", or a change to the Resolution field for resolved and reopened. Its action is "Send
  web request", by POST to the tunnel's URL, with your own data as the body:

      {"event": "created", "issue": "{{issue.key}}"}

  `event` is `created`, `transitioned`, `commented`, `resolved` or `reopened`. Add a header
  `X-Soundscape-Secret` set to the secret, and tick "Hidden" so the rule's audit log doesn't show
  it. Basic auth with the secret as the password works too. A request may also carry an `"id"`,
  and a repeated id counts once.

Use one or the other for each event, not both, as soundscape can't tell an admin webhook and an
Automation rule for the same change apart.

**Nothing counts twice.** The five issue rates come from one place. Without `listen=`, polls count
them. With `listen=`, only webhooks count them, and polls fetch just the levels and SLA breaches.
So with `listen=` but no tunnel, or no webhook set up, the issue rates stay at 0. Every change and
comment has its own key, so overlapping polls count it once, and so does a delivery Jira retries
under the same `X-Atlassian-Webhook-Identifier`. Jira sends a comment twice, as `comment_created`
and as an `issue_updated`; only `comment_created` counts. Polls count only events since soundscape
started. A source that can't poll for over an hour misses what happened meanwhile.

**Metrics.**

* Events per second: `issues_created`, `issues_transitioned` (status changes),
  `issues_commented`, `issues_resolved` (a resolution set) and `issues_reopened` (a resolution
  cleared).
* SLAs: `sla_breached_open`, the open issues breaching any `sla=` field, and `sla_breached`, the
  issues newly in it, per second. Breaches already open at startup aren't counted as new.
* `requests_waiting`: the issues in the `waiting=` status.
* Diagnostics: `stale_s` (seconds since the last good poll), `poll_failures` (failed polls in a
  row) and `webhooks_received` (authenticated deliveries per second, retries included).

`mappings/jira.yaml` plays status changes as `activity`, comments as `flow`, open SLA breaches as
`trouble` and new issues as `quirks`. Its ranges are placeholders. It also binds the forest's
[village workshop](#village-and-industry), one sound per issue event.

### GitHub Actions

`--source github` watches GitHub Actions in a list of repos. It holds the runs queued and in
progress as levels, turns runs succeeding and failing into per-second rates, and notes which
repos' watched branch is red.

    GITHUB_TOKEN=... go run ./cmd/soundscape \
      --source github:acme,repos=api+web+docs

**Token.** It needs a token from `GITHUB_TOKEN` or `--token`. A fine-grained personal access
token with read access to Actions (and the metadata that comes with it) on the repos is enough.
An organisation may need to approve fine-grained tokens before they work. GitHub answers 404,
not 403, for a private repo the token can't see, so a 404 at startup usually means the token
lacks access rather than a misspelt name. A classic token needs the `repo` scope for private
repos.

**Options.**

* `repos`: the repos to watch, joined with `+`. Each is a name, under the `OWNER` target, or
  `owner/name`. There's no default list.
* `branch`: the branch whose builds can go red, in every repo. Without it, each repo's default
  branch is watched.
* `interval`: how often to poll, such as `interval=1m`. The default is 30s, and it can't be under
  10s.
* `listen`: an address for the webhook receiver, such as `listen=:8790`.
* `url`: the API's base URL, which defaults to `https://api.github.com`.

**Polling.** Each poll makes two calls per repo, one after the other: the newest 50 runs on any
branch, and the watched branch's newest 50 completed runs. Each call sends the ETag of the
last answer, and GitHub doesn't count a 304 (nothing changed) against the rate limit. A busy repo
changes its runs often, so most polls of it still cost a request. Seven repos every 30 seconds is
at most 1,680 requests an hour, well under the 5,000 a token gets. The source honours
`retry-after`, waits for the reset when no requests are left, and otherwise backs off for at
least a minute after a 403 or 429. That includes a 403 whose message says it's a secondary rate
limit. At startup, any other 403 ends the run, as it usually means the token lacks access.

**Webhooks.** Polling sees a run up to one interval late. With a webhook, it counts at once:

1. Choose a secret of 16 bytes or more, and set it in `GITHUB_WEBHOOK_SECRET`. It's never taken
   from `--source`, because the source is logged at startup.
2. Run with `listen=`, such as `--source github:acme,repos=api,listen=:8790`, and give
   that port a public HTTPS URL, through a tunnel or a reverse proxy. GitHub can't reach a laptop
   behind NAT without one.
3. Add a webhook to each repo, or one to the organisation, which needs a repo admin or an
   organisation owner. Set its payload URL to the tunnel's URL, its content type to
   `application/json`, and its secret to the same secret. Choose individual events: Workflow
   runs, Workflow jobs and Check suites.

Every delivery must be signed (`X-Hub-Signature-256`), and only the watched repos count. A run
counts once, whether the webhook or the poll sees it first, and a redelivery counts once. Every
signed delivery gets 204, even one soundscape ignores.

**Metrics.**

* Levels from the last poll, moved at once by webhooks: `runs_queued` and `runs_in_progress`, on
  any branch, among each repo's newest 50 runs.
* `branches_red`: how many repos' watched branch is red. A branch is red while any workflow's
  latest run that passed or failed has failed, timed out or failed to start. A cancelled or
  skipped run leaves it as it was. A pull request from a fork's branch of the same name isn't a
  build of the watched branch, so it never turns it red.
* `red_for_s`: how long the branch red longest has been red, from the oldest of its failures in
  a row. It only sees the newest 50 completed runs, so it can fall short.
* Events per second: `runs_succeeded` and `runs_failed`. Runs already finished at startup aren't
  counted. With webhooks, check suites from CI apps other than GitHub Actions count as runs too.
* Webhooks only: `jobs_started` and `jobs_failed`, per second.
* Diagnostics: `stale_s` (seconds since the last good poll), `poll_failures` (failed polls in a
  row) and `webhooks_received` (signed deliveries per second).

The source waits for one good poll before its first tick. A rejected token, a repo it can't see
or a wrong `url` ends the run with a hint. Any other failure, at startup or later, is retried
with backoff of up to five minutes. Later failures keep the last good values.

`mappings/github.yaml` plays runs in progress as `activity`, queued runs as `flow`, red branches
as `trouble` and failed runs as `quirks`. Any red branch is full `trouble`. Its other ranges are
placeholders. It also binds the forest's [distant industry](#village-and-industry).

### Replaying recordings

`--source file:PATH` replays a recording of a source's metrics, through whichever mapping fits
them, so a period can be heard again, or rendered:

    go run ./cmd/soundscape --source file:monday.csv --mappings fastly

Make one from any source with `--output telemetry:`, which writes each tick's raw metrics, before
the mapping, as JSON Lines or CSV. Alongside the speakers, or on its own to record quietly:

    go run ./cmd/soundscape --source wikipedia --output telemetry:monday.jsonl

Once a metric has turned up, every later tick records it, as 0 when the source left it out (as
Wikipedia does with whatever didn't happen that second), so a recording replays exactly as the run
played; with `--seed`, to the bit. A CSV gains a column when a new metric turns up.

It reads four formats, told apart by the extension, or by `format=` for any other:

| `format=`    | Extensions                    | Looks like |
|--------------|-------------------------------|------------|
| `csv`        | `.csv`                        | a header row, then `timestamp,requests,errors` rows; the time column is `timestamp`, `time` or `ts`, else the first |
| `jsonl`      | `.jsonl`, `.ndjson`, `.json`  | `{"ts": 1696000000, "requests": 4500}` per line; nested objects become `a.b` |
| `influx`     | `.lp`, `.influx`, `.line`     | InfluxDB line protocol: `fastly,service=x requests=4500 1696000000000000000`, a series per field, named `fastly.requests` |
| `prometheus` | `.prom`, `.om`, `.metrics`    | Prometheus or OpenMetrics text, as used for backfilling: `requests{code="200"} 4500 1696000000000` |
| `apache`     | `.log`                        | a web server's access log; see below |
| `pcap`       | `.pcap`, `.pcapng`, `.cap`    | a packet capture, from tcpdump or Wireshark; see below |

Every sample needs a timestamp: Unix seconds, milliseconds, microseconds or nanoseconds (told
apart by size), or, in CSV and JSON, an RFC 3339 date. A recording plays a tick a second; a
series keeps its last value for up to five minutes, so data scraped every 15 seconds plays
smoothly, and a longer gap is skipped. A series with labels or tags can be named exactly, as
`requests{code="200"}` (labels sorted), or as plain `requests`, summed across its labels.
Prometheus counters become per-second rates, as `rate()` would make them.

#### Access logs

An access log has a line per request rather than metrics, so it's counted into them, a second at
a time: `requests`, `bytes`, `status_1xx` to `status_5xx`, `method_get`, `method_post` and so on
(`method_other` for the rest), and `clients` (distinct addresses). If the log records how long
each request took, there's also `response_ms` and `response_ms_max`, the mean and the slowest. A
second with no requests counts 0; a lull of more than five minutes is skipped. `mappings/apache.yaml`
plays these, and is the default for an access log:

    go run ./cmd/soundscape --source file:/var/log/apache2/access.log

It reads Apache's and nginx's Common and Combined Log Formats as they are (nginx's extra fields on
the end are fine). For any other, give the server's `LogFormat` as `logformat=`, quoted for the
shell, e.g. for one with response times:

    go run ./cmd/soundscape --source 'file:access.log,logformat=%h %l %u %t "%r" %>s %b %D'

It needs a time (`%t`, in the default format) and a status (`%>s` or `%s`), and uses `%h` or `%a`
for clients, `%r` or `%m` for methods, `%b`, `%B` or `%O` for bytes, and `%D`, `%T` or `%{ms}T`
for response times; anything else is matched and ignored. The `logformat` can't contain a comma.
Lines that don't fit are skipped (the count is logged), unless most don't.

#### Packet captures

A packet capture, pcap or pcapng, from tcpdump, Wireshark and the like, is counted the same way:
`packets` and `bytes`, the same for `tcp_`, `udp_`, `icmp_` and `other_` (as in `tcp_bytes`),
`tcp_syn`, `tcp_rst` and `tcp_fin` (connections opened, reset and closed), `hosts` (distinct
sources), `flows` (distinct conversations), `dns_queries` and `dns_failures` (answers saying a name
doesn't exist, or the server failed). `mappings/pcap.yaml` plays them, and is the default for a
capture: more conversations, more birdsong; bytes, the river; resets, a storm; failed lookups, the
woodpecker.

    sudo tcpdump -i en0 -w lunch.pcap        # Ctrl+C to stop
    go run ./cmd/soundscape --source file:lunch.pcap

Without an output that plays live, a recording renders as fast as it can, start to finish, with
no `--duration` needed. `loop=true` plays it again and again, for an installation; then
`--duration` says how much to render.

`speed=` makes a time-lapse: `speed=60` plays an hour of the recording in a minute, `speed=0.5`
plays it at half speed. The soundscape keeps its own pace, a tick a second, each tick covering
`speed` seconds of the recording: averaged when faster, so a spike still counts, and repeated when
slower. Its slow parts, such as the forest's storm building, keep their own pace too, so a short
incident at high speed may only start one:

    go run ./cmd/soundscape --source file:access.log,speed=60 --output file:day.mp3

### Several sources

`--source` can be given more than once, to hear several sources together, such as Sentry's errors
and Better Stack's incidents. Each source's metrics then reach the mapping prefixed with its kind
and a dot, so `errors` becomes `sentry.errors` and `incidents_open_acknowledged` becomes
`betterstack.incidents_open_acknowledged`. Several sources need `--mappings`. Two are bundled:
`mappings/incidents.yaml`, for Sentry and Better Stack together (see
[Production sounds](#production-sounds)), and `mappings/all.yaml`, which adds Jira and GitHub
Actions (see [Village and industry](#village-and-industry)). For anything else, write your own
like the example below:

    go run ./cmd/soundscape --source sentry:acme,listen=:8787 --source betterstack:listen=:8788 \
      --mappings incidents

A mapping input can combine several metrics into one with `metrics:` and `combine: max`, `sum` or
`mean`. They're combined before `smoothing` and `normalise`. For `max` and `sum` a metric a tick
lacks counts as 0; `mean` averages only the metrics the tick has, so a source that hasn't reported
yet doesn't count:

    inputs:
      trouble:
        metrics: [sentry.alerts_critical, betterstack.incidents_open_unacknowledged]
        combine: max
      quirks:
        metric: sentry.issues_new
        normalise: { min: 0, max: 0.2 }

`metrics:` works with a single source too, without the prefixes.

* Every source takes `name=`, which replaces the kind in the prefix. Two sources of one kind need
  one each, such as `--source sentry:acme,name=prod --source sentry:acme,name=staging,project=web`.
  Names are lower-case letters, digits, `-` and `_`. With one source, `name=` changes nothing and
  metrics aren't prefixed, so every mapping and command line from before still works.
* `--token` is refused with several sources. Each reads its own variable instead
  (`SENTRY_AUTH_TOKEN`, `BETTERSTACK_API_TOKEN`, `JIRA_API_TOKEN`, and so on). Two sources of one kind share those
  variables, including `SENTRY_CLIENT_SECRET`, and need different `listen=` addresses.
* `prometheus` can't be run with other sources, since its mapping holds queries, not metrics.
* Sources tick at their own pace. A tick goes to the theme once every source has ticked again,
  or after two seconds. A source that ticked twice meanwhile gives the average, and one that
  hasn't ticked in time repeats its last values. A source that hasn't ticked at all yet is left
  out, so its inputs read as 0 at first.
* When one source fails or a recording ends, the run stops.
* A polled source's data can go stale, and every source takes `stale_after=` to say when. See
  [When data goes quiet](#when-data-goes-quiet).
* Several sources always play in real time, even with `--duration` and only offline outputs. To
  render them faster, record them with `--output telemetry:day.jsonl`. The recording holds the
  prefixed names, so it replays through one file source with the same mapping:
  `--source file:day.jsonl --mappings ./incidents.yaml`.

### When data goes quiet

A source that polls an API (Sentry, Better Stack, Jira and GitHub Actions) can stop getting
answers: its token expires, the API is down, or the network drops. Its levels would then stay
where they were, and the soundscape would play on as though nothing had changed. Instead, each
such source's data counts as stale once its last good poll is more than three of its poll
intervals ago: 90 seconds for Sentry and Better Stack at their default 30-second interval, three
minutes for Jira. `stale_after=` on any `--source` changes that, such as
`--source jira:acme,projects=OPS,stale_after=10m`.

Only good polls keep a source fresh. Webhooks don't, because the levels a source holds (monitors
down, incidents open, branches red) come from its polls, and those are what would be out of date.
Webhooks still play while polls fail, but their events are dropped once the source is stale.

While a source is stale:

* its events stop, and its event metrics' rates read 0, so nothing it last heard plays on as
  though it were news;
* its levels hold their last values, rather than dropping to 0, which would sound like "all
  clear"; the thinned music says they may be out of date;
* the soundscape logs `freshness: NAME is stale`, and `freshness: NAME is back` when a good poll
  comes in.

Each polled source adds a `fresh` metric, 1 or 0, to its ticks. The bundled mappings bind it to
`data_fresh`: `all.yaml` and `incidents.yaml` take the mean over their sources, the share that
are fresh, and the single-source mappings take the source's own. The forest's mood then:

* plays in full while every source is fresh;
* drops to half and muffles its beds while some are stale;
* stops the music while all are, leaving only the forest floor;
* fades back in over five seconds when data returns, with no burst of events.

`jira.yaml` and `github.yaml` bind no `threat`, so with either alone the forest has no music to
stop. The simulation and recordings don't poll, so they never go stale, and the other bundled
themes don't follow `data_fresh`.

## Themes and mappings

A theme's sounds each follow an **input**, a named value from 0 to 1. A mapping says where each
input comes from and how it's scaled:

    # themes/forest/theme.yaml          # mappings/wikipedia.yaml
    sounds:                             inputs:
      - name: birds                       activity:
        type: probabilistic                 metric: edits
        input: activity                     smoothing: 8
        ...                                 normalise: { min: 1, max: 40 }

Input names are free, but the bundled themes and mappings use a conventional set, so they
interoperate:

| Input      | Meaning                    | Fastly           | Wikipedia       | Forest      | Market       | Road |
|------------|----------------------------|------------------|-----------------|-------------|--------------|------|
| `activity` | how much is happening      | `requests`       | `edits`         | birdsong    | crowd, chatter | traffic, quiet street to highway |
| `flow`     | how much is moving through | `resp_body_bytes`| `bytes_changed` | river, splashes | accordion | motorbikes |
| `trouble`  | things going wrong         | `errors`         | `log_delete`    | –           | dropped bottles | tyre screeches |
| `quirks`   | minor oddities             | `all_status_4xx` | `new_pages`     | woodpecker  | –            | car horns |

The `pentatonic` theme plays a melody on `activity`, a bass line on `flow`, and notes from
outside its scale on `trouble`.

An input the mapping doesn't provide reads as 0 (with a warning at startup, unless the theme
lists it under `optional_inputs`).

* In a mapping, `smoothing` is a time constant in seconds, and `normalise` maps the raw value
  logarithmically into 0..1.
* In a theme, `type: probabilistic` turns an input into a Poisson-scheduled event rate,
  `type: continuous` ramps it into `min_value..max_value`, `type: flock` sends groups of
  callers over, which swell in, peak overhead and fade away as they cross from one side to the
  other, and `type: crowd` gathers people who come and go with the input, chat, and now and then
  all react at once.
* A theme's `weather` makes an input of its own from one of the mapping's, with a slow life of
  its own: a storm that builds up, gusts, and takes its time to clear. Sounds use it like any other
  input; the forest's rain and thunder follow a storm driven by `trouble`.
* `output` selects how that's realised: `note`/`cc` (MIDI, played live, through a SoundFont, or
  recorded to a file) or
  `sample`/`sample_loop` (WAV playback, via the sample player). See DEVELOPMENT.md for the full
  vocabulary, including how two `sample_loop` sounds crossfade.

A theme is a directory: `theme.yaml` plus a `samples/` folder, so it's self-contained wherever
it's run from (`sample_group` paths resolve relative to the theme file).

A theme or mapping can be given by name, `--theme road` or `--mappings fastly`, which means
`themes/road/theme.yaml` or `mappings/fastly.yaml` under the current directory, or by path, such
as `--theme ~/mine/theme.yaml` or `--theme ~/mine`.

### Mood

A theme's `mood` sets the music for how things are going, as a game's music turns tense when
there's danger. It follows two of the mapping's inputs: `threat`, which means something is
wrong, and, optionally, `recovering`, which means it's been put right but isn't yet confirmed.
From them it keeps one of three moods: calm, threat or recovering.

    mood:
      threat: threat          # the input that means something is wrong
      recovering: recovering  # optional: put right, but not yet confirmed
      threshold: 0.5          # an input is on at or above this
      confirm: 15             # seconds threat must stay on before the mood turns to threat
      hold: 60                # seconds threat must stay off before the mood leaves threat
      settle: 180             # seconds of quiet in recovering before calm
      crossfade: 8            # seconds to fade from one mood to the next

There are no defaults: a setting left out is 0, and `threshold` and `crossfade` must be more
than 0. The mood provides three inputs, `mood_calm`, `mood_threat` and
`mood_recovering`, which fade between 0 and 1 as the mood changes. Three `sample_loop` beds on
them, each with `min_value: 0`, crossfade at equal power. Inputs are clamped to 0..1 first, so a
mapping may pass a count of open incidents with no `normalise`. Lights can follow the mood's
inputs too.

A mood can also follow how much of its data is current, so that silence never means "all is
well" when it really means "we can't see":

    mood:
      fresh: data_fresh       # optional: how much of the data is current, from 0 to 1
      thin: 0.5               # how loud the music is while some data is stale (default 0.5)
      fade: 5                 # seconds each change takes (default 5)

While `fresh` is 1 the music plays in full. Below 1 it drops to `thin`, and the mood's fourth
input, `mood_thin`, rises to 1. A `sample_loop` with `muffle: mood_thin` is then low-passed, so
the music sounds distant, as though from another room, rather than just quieter. At 0 the music
goes. Each change takes `fade` seconds, so music coming back fades in rather than starting at
once. A mood without `fresh`, or one whose mapping doesn't bind it, plays as before. See
[When data goes quiet](#when-data-goes-quiet).

### Production sounds

The forest also plays production signals, as you might hear a wood change around you. Each has
its own sound, on an input of its own:

| Input | Forest | `sentry.yaml` | `betterstack.yaml` |
|---|---|---|---|
| `new_issues` | crows | `issues_new` | – |
| `unhandled` | grass rustling | `error_events_unhandled` | – |
| `fatal` | a single raven's croak | `error_events_fatal` | – |
| `regressions` | magpies chattering | `issues_regressed` | – |
| `resolutions` | a soft wind chime | `issues_resolved` | `incidents_resolved` |
| `retries` | a frog's croak, one an attempt | `upstream_attempts` | – |
| `timeouts` | a creaking branch | `timeouts` | – |
| `cron_failures` | a tawny owl's hoot | `cron_failures` | – |
| `outages` | a blackbird's alarm call | `uptime_failures` | `incidents_started` |
| `threat` | the mood's threat | `alerts_critical`, `uptime_down`, `crons_failing` | `incidents_open_unacknowledged`, `monitors_down` |
| `recovering` | the mood's recovering | `alerts_warning` | `incidents_open_acknowledged` |

The event inputs are one sound to one event. With a source that reports events, each plays
once, keeping the events' real spacing (see [Event timing](#event-timing)). Otherwise, as under
simulate or a recording, a mapping's rate of events a second, with no `smoothing` or
`normalise`, drives each sound's 0..1 rate, so the sounds come about as often as the events do,
at random moments. Most of these need Sentry's webhooks (`listen=`); `uptime_down` and
`crons_failing` are polled.

#### Event timing

Sources find out about events late: a poll every minute, say, learns of a ticket a minute after
it was made. Played the moment the poll came back, a minute's tickets would sound together. So
Sentry, Better Stack, Jira and GitHub Actions also report each event on its own, with when it
happened, and a sound with `trigger: events` plays once for each, a fixed delay behind it:

- An event found by polling plays a poll interval and ten seconds after it happened, by when the
  poll that finds it is usually back. Tickets made at 10:00:05 and 10:00:30, polled every minute,
  ring at 10:01:15 and 10:01:40.
- An event from a webhook plays five seconds after it arrived.
- An event with no time of its own, such as a new SLA breach, is placed evenly across the time
  since the last poll.

The sound plays at the top of its velocity range, at least `min_gap` seconds (default 1) after
its last, so events at the same moment are spread out rather than heard as one. If more than
`max_queued` (default 8) are waiting their turn, the rest are dropped, and a line is logged at
most once a minute. An event that turns up late plays at once, and one over two minutes late
is dropped, so a slow poll doesn't bring a burst. Events before soundscape started aren't
played.

Events go through a mapping input's `metric` or `metrics`; with `combine`, every bound metric's
events count. `combine: max` doesn't merge them, so an outage two sources both report plays
twice. An input that reads both an event metric and a plain rate is driven by its events
alone, and the rate is ignored. Without events, as under simulate, a recording or a source that reports none, a
`trigger: events` sound plays from its `rate` as before.

The forest's mood follows `threat` and `recovering`, and plays three music beds: one CC0 tune at
100 bpm, in F major while calm, in F minor under threat, and on its dominant while recovering,
so the return to calm resolves it. The mood waits 15 seconds before turning to threat, 60 before
leaving it, and 180 of quiet before calm. It also follows `data_fresh`: the music halves and is
muffled while some sources are stale, and stops when all are, leaving the forest floor.

`mappings/incidents.yaml` plays Sentry and Better Stack together. Where both can report one
thing, such as an outage, it takes the larger of the two in each one-second tick. The sources
seldom report the same outage in the same second, so an outage both see usually plays twice, once
for each. To hear it once, bind `outages` to one source's metric:

    soundscape --source sentry:acme,listen=:8787 --source betterstack:listen=:8788 \
      --mappings incidents --theme forest

These inputs are optional: the forest lists them under `optional_inputs`, so a mapping may leave
them out. A sound on an unbound input stays silent, and the mood is silent while `threat` is
unbound. The other bundled mappings (apache, fastly, github, jira, pcap, prometheus, wikipedia)
bind none of them, so the forest sounds as it always has with them. `mappings/simulate.yaml` and
`mappings/all.yaml` bind them all. With simulate, the beds and every sound can be heard with no
data source: the simulation holds an incident open for four minutes in every twenty, from five
minutes in, and the event sounds come in clusters at the tops of its cycles. `soundscape validate`
and the startup warning only check a theme's required inputs.

### Village and industry

Further off than the forest's own sounds, a village workshop plays Jira's tickets and distant
industry plays CI builds. Each is a layer of optional inputs, so it stays silent unless a mapping
binds it:

| Input | Forest | `jira.yaml` / `github.yaml` |
|---|---|---|
| `tickets_new` | a hand bell | `issues_created` |
| `tickets_moved` | footsteps on a wooden floor | `issues_transitioned` |
| `tickets_commented` | a pen scratching | `issues_commented` |
| `tickets_resolved` | a soft woodblock tap | `issues_resolved` |
| `sla_breaches` | urgent knocking at a door | `sla_breached` |
| `builds_running` | machinery humming and a hammer on an anvil, louder as more run | `runs_in_progress` + `runs_queued`, scaled to 6 |
| `builds_passed` | a short hiss of steam | `runs_succeeded` |
| `builds_failed` | a metal clank | `runs_failed` |
| `main_red` | a factory buzzer, about once in twenty seconds while red | `branches_red` |

The ticket and build events are one sound to one event, as the production sounds are. The
machinery is two loops, whose gain follows `builds_running`. `main_red` takes the count of red
branches with no `normalise`, so any red branch clamps it to 1, and the buzzer keeps sounding
until every watched branch is green again.

Distance is quieter playing and a duller sound. The village plays at velocities of 0.5 or less,
and the industry at 0.4 or less. Their recordings have a gentle low-pass baked in: about 2.5 kHz
for the village and 1.2 kHz for the industry. The engine itself has no distance setting.

`mappings/all.yaml` plays all four sources together, for the whole scene: the forest's production
sounds and mood from Sentry and Better Stack, as in `incidents.yaml`, the village from Jira and
the industry from GitHub Actions:

    soundscape --source sentry:acme,listen=:8787 --source betterstack:listen=:8788 \
      --source jira:acme.atlassian.net,projects=OPS+SUP,listen=:8789 \
      --source github:acme,repos=api+web,listen=:8790 \
      --mappings all --theme forest --output stream

Each source needs its own token and, with `listen=`, its own webhook secret; see its section
above. `mappings/jira.yaml` and `mappings/github.yaml` bind their layer on their own, and
`mappings/simulate.yaml` binds both, so they can be heard with no data source. The other bundled
mappings leave them out.

### Built-in themes and mappings

Built with `-tags embed`, the binary carries the bundled themes, their samples and the mappings
inside it, so it plays with nothing beside it, from any directory:

    go build -tags embed -o soundscape ./cmd/soundscape
    go install -tags embed github.com/simonwistow/soundscape/cmd/soundscape@latest

That adds about 18 MB to it. A name is still looked for on disk first, and only then among the
built-in ones, so a copy on disk takes over: run from a checkout, it plays the files you can see
and edit. A path is always read from disk.

### Leaving parts out

Most sources, outputs and drivers can be left out with a build tag, for a smaller binary, or one
that builds without their dependencies:

| tag | leaves out |
|---|---|
| `nooto` | oto, the speakers' default audio library (ALSA, through cgo, on Linux) |
| `nohue` | Philips Hue lights and `soundscape hue` |
| `nomidi` | the `midi`, `midi-virtual` and `midi-file` outputs and `soundscape midi` (RtMidi, through cgo) |
| `noosc` | the `osc` output |
| `norecord` | the `file` output, recording WAV and MP3 |
| `nostream` | the `stream` output |
| `notelemetry` | the `file` source and the `telemetry` output |
| `nobetterstack`, `nofastly`, `nogithub`, `nojira`, `noprometheus`, `nosentry`, `nowikipedia` | those sources |

    go build -tags nohue,nomidi -o soundscape ./cmd/soundscape

With all of them, soundscape builds without cgo (`CGO_ENABLED=0`), and keeps the `simulate`
source, the `console` and `lights` outputs and the theme commands; without an audio library it
can't play through the speakers. One tag works the other way: `malgo` adds a second audio library
(see [Outputs](#outputs)). `soundscape help` lists what a binary has.

List what a name can pick, and where each comes from:

    go run -tags embed ./cmd/soundscape themes

Copy a built-in theme, samples and all, or a mapping out of the binary to change it. With no
directory it goes to `themes/NAME` or `mappings/`, where it takes over from the built-in one; it
never overwrites anything:

    soundscape export forest
    soundscape export wikipedia my-mappings

## Outputs

`--output` says where the soundscape goes. With none it plays through the speakers; give it more
than once to send it to several places at once:

| `--output` | |
|---|---|
| `speakers[:backend=NAME]` | plays sample sounds, and note sounds with `--soundfont`, through the audio device |
| `file:PATH[,bitrate=KBPS]` | records what the speakers would play to a `.wav` or `.mp3` file |
| `stream[:ADDR][,sonos=IP][,bitrate=KBPS]` | serves what the speakers would play as an MP3 stream on the LAN, for Sonos or any internet-radio player (see [Streaming](#streaming)) |
| `midi:PORT` | sends note and cc sounds to a MIDI port, live |
| `midi-virtual:NAME` | creates a virtual MIDI port and sends note and cc sounds to it, live |
| `midi-file:PATH` | writes note and cc sounds to a Standard MIDI File |
| `osc:HOST:PORT[,prefix=/PREFIX]` | sends every event as an OSC message over UDP |
| `telemetry:PATH[,format=jsonl\|csv]` | records the source's raw metrics, for `--source file:` to replay |
| `lights:PATH[,preview=true]` | drives coloured lights from the theme's inputs, as the lights file says (see [LIGHTS.md](LIGHTS.md)); `preview=true` shows them on the console |
| `console` | prints every event |

Options follow the target after commas, as `key=value`. Without `speakers` (say, with just
`--output osc:...`) nothing is played here, so another program can play the samples instead.

The speakers play through [oto](https://github.com/ebitengine/oto). A build with `-tags malgo`
adds [miniaudio](https://miniaud.io/) (through malgo) as a second way, picked with
`--output speakers:backend=malgo`, in case oto can't reach a device. It needs cgo, and a C
compiler, to build. `soundscape help` lists the backends a binary has. Both follow the system's
default output when it changes, AirPlay included.

## Recording

`file:` records the soundscape as it plays, WAV or MP3 by the file's extension. Give
`speakers` too, to hear it while it records:

    go run ./cmd/soundscape --theme forest --output speakers --output file:forest.mp3

Without `speakers` it records silently, in real time, which needs no sound card, so it can run
on a server. Several files can be written at once. Stop with Ctrl+C; the files are finished on
the way out.

WAV is 16-bit stereo at 44.1 kHz; a WAV can hold about 6.7 hours, after which it stops (and says
so) while the rest carries on. MP3 is constant bitrate, 256 kbps unless the `bitrate` option says
otherwise (`file:forest.mp3,bitrate=192`; 32 to 320). It's encoded in pure Go with
[shine](https://github.com/braheezy/shine-mp3), a simple encoder: at 256 kbps it was
indistinguishable from LAME on the forest storm, but lower bitrates cost it more than they would
LAME.

A recording holds what the speakers play: sample sounds, and note sounds with `--soundfont`. For
the notes themselves, use `midi-file:`.

`--duration` stops a run after that much soundscape. When the source can be replayed
(`simulate`, or a `file`) and every output is offline (`file`, `midi-file`, `console`), it doesn't wait for the
clock: it renders as fast as it can, about a hundred times real time for the forest.

    go run ./cmd/soundscape --theme forest --duration 1h --seed 42 --output file:forest.mp3

With `--seed`, a render comes out the same, to the bit, every time. A recording that doesn't
loop renders to its end without a `--duration`. With a live source (Fastly,
Prometheus, Wikipedia) or a live output, `--duration` runs in real time and then stops.

## Streaming

`stream` serves the soundscape as an endless MP3 stream over HTTP, as an internet radio station
does. A Sonos system, or any player on the same network, can play it. Only the soundscape goes
into the stream, not the machine's other sounds. Give `--output stream` on its own, without
`speakers`, to hear it only on the player:

    go run ./cmd/soundscape --theme forest --output stream

It listens on port 8000 and logs the URL to give the player, at the machine's address on the LAN:

    streaming at http://192.168.1.10:8000/stream.mp3 (for Sonos: x-rincon-mp3radio://192.168.1.10:8000/stream.mp3)

Try it first with VLC (Open Network Stream) or `ffplay http://192.168.1.10:8000/stream.mp3`. The
`x-rincon-mp3radio://` form tells a Sonos speaker to play the URL as a radio station, which never
ends, rather than as a track.

`sonos=IP` tells that Sonos speaker to play the stream, so no app is needed:

    go run ./cmd/soundscape --theme forest --output stream:sonos=192.168.1.20

The Sonos app shows each speaker's IP address on the system's About page. soundscape asks the
speaker over UPnP, on port 1400, as soon as the stream is up, and logs whether it took it. If
the speaker is grouped with others, give the IP of the group's coordinator, the speaker that
leads the group: the others refuse with UPnP error 800. If the speaker refuses for any reason,
the stream carries on, and the logged URL can still be given to a player by hand. Stopping
soundscape ends the stream, and the speaker stops with it.

`stream:9000` listens on another port, and `stream:192.168.1.10:8000` on one address only. Give
the address on a machine with a VPN or several networks, as the one soundscape picks may not be
the one the player can reach. MP3 is 256 kbps unless the `bitrate` option says otherwise
(`stream:bitrate=192`). Players buffer a few seconds, so the stream lags the speakers.

Up to eight players can listen at once. A player that falls more than about eight seconds
behind is dropped, so it never holds up the soundscape. Anyone on the LAN can listen: there's
no password.

On macOS, the first run asks whether to accept incoming connections. Allow it, or players can't
connect. `go run` builds a new binary each time, so it can ask again; `go build` once to avoid
that.

A theme with no sample sounds needs `--soundfont`: without it there's no mix, so nothing is
streamed and no URL is logged.

## MIDI

A theme's `note`/`cc`-output sounds can be sent, live, to anything that plays MIDI: a hardware
synth, a DAW, or a software instrument. No hardware is needed.

Create a virtual MIDI port called `soundscape`, which other software sees as a MIDI input:

    go run ./cmd/soundscape --theme pentatonic --output midi-virtual:soundscape

On macOS, GarageBand plays it with no setup: create an empty project with a Software Instrument
track, and it plays whatever arrives on any MIDI input. On Linux, connect the port to a synth such
as FluidSynth with `aconnect` (or watch the raw messages with `aseqdump`). Windows has no virtual
ports.

Or send to a MIDI output port that already exists, such as a synth or macOS's IAC Driver (enable
it in Audio MIDI Setup). A name that matches no port exactly can be part of one name, so `IAC`
finds `IAC Driver Bus 1`:

    go run ./cmd/soundscape midi ports
    go run ./cmd/soundscape --theme pentatonic --output midi:IAC

Each sound's `channel` (0-15) becomes its MIDI channel (1-16 in most software), so a DAW can give
each sound its own instrument.

Play the same sounds through a SoundFont, with no other software. Any General MIDI SoundFont
will do, such as the freely licensed
[GeneralUser GS](https://github.com/mrbumpy409/GeneralUser-GS):

    go run ./cmd/soundscape --theme pentatonic --soundfont /path/to/your.sf2

A sound's `program` picks its instrument, on a SoundFont or on any General MIDI synth or DAW that
follows program changes (GarageBand doesn't). In General MIDI, 11 is a vibraphone, 32 an acoustic
bass, and so on; list the instruments in a SoundFont, with the `bank` and `program` that select
each, with:

    go run ./cmd/soundscape soundfont presets /path/to/your.sf2

A program belongs to a MIDI channel, so sounds that share a channel share an instrument.

Or record them as a Standard MIDI File (finalized on exit, including Ctrl+C):

    go run ./cmd/soundscape --theme pentatonic --output midi-file:session.mid

Live MIDI, a SoundFont and a MIDI file can all be used at once, alongside a theme's samples:
the SoundFont plays through `--output speakers`, the default, so add it back when giving others:

    go run ./cmd/soundscape --theme pentatonic --soundfont /path/to/your.sf2 \
        --output speakers --output midi-file:session.mid

## OSC

Every event, from every kind of sound, can be sent as an [Open Sound Control](https://opensoundcontrol.stanford.edu/)
message over UDP, for SuperCollider, Max, Pure Data, TouchDesigner or anything else that speaks
OSC to play, or react to, as it likes:

    go run ./cmd/soundscape --theme forest --output osc:localhost:57120

Each message is addressed by the sound that made it, so a receiver can pick sounds out with one
pattern match:

| Address | Arguments |
|---|---|
| `/soundscape/<sound>/note` | `i` pitch, `i` velocity, `i` duration_ms, `i` channel |
| `/soundscape/<sound>/sample` | `s` group, `f` pitch, `f` gain, `f` pan, `i` duration_ms, `i` channel |
| `/soundscape/<sound>/loop` | `s` group, `f` pitch, `f` gain, `f` pan, `i` channel |
| `/soundscape/<sound>/control` | `f` value, `i` controller, `i` channel |
| `/soundscape/program` | `i` channel, `i` bank, `i` program |

A sample's group is its `sample_group` directory's name (e.g. `birds`) and its pitch a playback
ratio (1 is as recorded); pan runs from -1 (left) to 1 (right). A loop's message comes every tick
while it plays, with its current gain, so it doubles as a continuous control. The `prefix` option
changes `/soundscape`, e.g. `--output osc:localhost:57120,prefix=/forest`.

With just `--output osc:...`, the samples are left to the receiver. To hear them through the
speakers as well, add `--output speakers`.

`examples/osc/supercollider.scd` is a receiver to start from: it plays a theme's samples in
SuperCollider, from the OSC messages, much as the built-in player does.

    /Applications/SuperCollider.app/Contents/MacOS/sclang examples/osc/supercollider.scd themes/forest/samples
    go run ./cmd/soundscape --theme forest --output osc:localhost:57120

## Lights

Philips Hue lamps can follow the soundscape too, drifting from green to red as errors creep in or
flashing with every bird:

    go run ./cmd/soundscape hue pair --bridge 192.168.1.20   # once; press the bridge's button
    go run ./cmd/soundscape hue list
    go run ./cmd/soundscape --output speakers --output lights:lights/study.yaml

See [LIGHTS.md](LIGHTS.md) for lights files, pulses and the drivers.

## More options

`soundscape help` lists the commands (`validate`, `themes`, `export`, and those a part such as
`hue` or `midi` brings) and the flags for playing.

Pin the random seed for a reproducible run:

    go run ./cmd/soundscape --seed 42

Stop after ten minutes:

    go run ./cmd/soundscape --duration 10m

Log the raw metrics as they arrive:

    go run ./cmd/soundscape --source wikipedia --verbose

Play two sources at once, each metric prefixed with its source's name (see
[Several sources](#several-sources)):

    go run ./cmd/soundscape --source wikipedia --source simulate --mappings mine.yaml

Validate a theme, and optionally check it against a mapping. This catches missing or duplicate
names, inverted ranges, out-of-range MIDI values, missing sample directories, unknown behaviour
or output kinds, and theme inputs the mapping doesn't provide:

    go run ./cmd/soundscape validate --source wikipedia forest

Edit the theme or mapping while a run is going and it hot-reloads automatically. Files are
checked once a second and validated before being applied, so an invalid edit is logged and
ignored rather than crashing or going silent. Tuning a mapping's `normalise` ranges against live
data this way is the quickest route to a good-sounding setup. Switching a mapping's source, or
changing Prometheus queries, needs a restart. Disable with `--watch=false`. A built-in theme or
mapping can't change, so it isn't watched: `soundscape export` it to edit it.

## Current state

* eight data sources: simulation, Wikipedia live edits, Prometheus, Fastly real-time analytics,
  Sentry, Better Stack Uptime monitors and incidents, Jira, and GitHub Actions
* source-independent themes: mappings bind source metrics to theme inputs, with exponential
  smoothing and log normalisation
* a Poisson event scheduler: a sound's `rate` is an expected events/second, not a per-tick
  probability, so a tick can naturally produce zero, one, or several events
* an abstract sound-event model (`event.Note`/`event.Sample`/`event.Control`) so the theme engine
  never depends on a specific output backend
* a real WAV sample player (`internal/sampler`): pitch shifting, velocity/pan, looping, click-free
  envelopes, voice stealing, and gain-smoothed crossfades between looping layers
* three complete example themes, `forest-glade`, `farmers-market` and `busy-road`, using real
  recordings (see ATTRIBUTION.md), so no SoundFont or external assets are needed to hear something,
  and a fourth, `pentatonic`, that plays MIDI notes
* an optional SoundFont backend (Go-MeltySynth) for `note`/`cc`-output sounds
* optional MIDI output for `note`/`cc`-output sounds: live, to a MIDI port or a virtual port of
  its own (RtMidi), and/or recorded as a Standard MIDI File
* console mode for development without audio

`cmd/gensamples` procedurally synthesizes placeholder sample assets (tone sweeps for chirps,
filtered noise for rivers/crowds/splashes), which is useful for bootstrapping a new theme before
real recordings are ready:

    go run ./cmd/gensamples --theme forest   # writes to themes/forest/samples
    go run ./cmd/gensamples --theme market   # writes to themes/market/samples

## Architecture

    internal/source      Source interface + the built-in simulation
    internal/telemetry   recorded telemetry: CSV, JSON Lines, Influx, Prometheus, access-log and pcap readers
    internal/wikipedia   Wikimedia recent-changes stream source
    internal/prometheus  Prometheus query source
    internal/fastly      Fastly real-time API source
    internal/sentry      Sentry events API and webhook source
    internal/betterstack Better Stack Uptime source: REST polling and incident webhooks
    internal/github      GitHub Actions source: workflow run polling and signed webhooks
    internal/mapping     mapping files: source metrics -> conditioned theme inputs
    internal/assets      finds themes and mappings, on disk or built in, and exports them
    internal/metrics     smoothing and normalisation
    internal/theme       YAML theme + behaviour engine
    internal/scheduler   Poisson event-rate scheduler
    internal/event       abstract sound-event model (Note/Sample/Control)
    internal/output      sound output abstraction (incl. Multi fan-out)
    internal/audio       the mixer: sources (sampler, synth) into sinks (speakers, files)
    internal/audio/oto   the speakers' default backend, oto
    internal/audio/malgo the speakers' miniaudio backend, built with -tags malgo
    internal/mp3         MP3 encoding, with shine
    internal/record      WAV and MP3 file sinks
    internal/stream      the MP3 stream sink, an HTTP server for players on the LAN
    internal/clock       real and virtual clocks, for live runs and fast renders
    internal/render      faster-than-real-time rendering on a virtual clock
    internal/synth       SoundFont output backend
    internal/sampler     WAV sample-player output backend
    internal/midi        MIDI output backends: live (RtMidi) and Standard MIDI File
    internal/osc         OSC output over UDP
    internal/lights      lights output: fixtures, palettes, easing, pulses, the console driver
    internal/hue         Philips Hue: pairing, and the hue (REST) and hue-entertainment (streaming) drivers
    internal/cli         the subcommands' registry: soundscape help, validate, hue pair, ...
    cmd/soundscape       CLI
    cmd/gensamples       placeholder sample asset generator
    internal/cmd/changelog  CHANGELOG.md linting and release tooling (see RELEASING.md)
    mappings/            bundled mappings, one per source
    lights/              example lights files
    themes/              bundled themes
    builtin.go           builds themes/ and mappings/ into the binary, with -tags embed

A `source.Source` just emits a timestamped `map[string]float64` each tick; a
`mapping.Conditioner` turns that into theme inputs; and the theme engine only depends on
`internal/event` and `internal/output`'s `Output` interface, never on a concrete source or
backend. To add a source, implement `Run(ctx, emit)` and register the kind with
`source.Register` in an `init()`: its name, target and options for `--source` and its help, how to
open it, whether a mapping gives it metrics or queries, and, if it isn't the one named after it,
which mapping it uses by default.

`cmd/soundscape` starts a backend for each `--output` (parsed by `output.ParseSpecs`). Each kind
of output is registered with `output.Register` by the package that implements it, with an `Open`
for one that takes events or a `Sink` for one that takes the audio mix, and says whether it can
keep up with a fast render. The speakers and files get one `audio.Mixer`: the sample player,
whenever the theme references any `sample_group`, and the SoundFont synth, if `--soundfont` is
given, render into it. Every backend that takes events runs at once via `output.Multi`. With none,
it falls back to the text-only Console backend. An output that also wants the inputs themselves,
not just events (lights, which drift with a whole input), implements `output.InputObserver`, and
the engine hands it the conditioned inputs, weather included, every tick. An output that binds to
the theme's names (`output.Rebinder`) hears about theme and mapping reloads; one with files of its
own (`output.Watcher`) has them watched; one that records the raw metrics is an
`output.TickObserver`.

Subcommands register themselves with `cli.Register` in an `init()`, in the package they belong
to, as lights drivers do with `lights.Register`: `internal/hue` brings `soundscape hue pair` and
`hue list`, `internal/midi` `midi ports`, `internal/synth` `soundfont presets`. A command with a
`Group` is typed as `soundscape GROUP NAME`. `cmd/soundscape` only has to import the package,
and `soundscape help` lists it. A part that can be left out has its import in a file of its own,
`cmd/soundscape/plugin_NAME.go`, built unless the `noNAME` tag is given (`//go:build !noNAME`);
`cmd/soundscape/plugins.go` imports the parts that are always built in. Add a new part's tag to
the table in [Leaving parts out](#leaving-parts-out) and to CI's build without them.

## Next steps

1. Add more stochastic actors alongside flocks, crowds and weather.
2. Add MIDI 2.0 output, once synths support it more widely.

## License

Soundscape is free software, licensed under the GNU General Public License version 3; see
[LICENSE](LICENSE). The recordings under `themes/*/samples/` are not covered by it: each keeps
its own license (public domain, CC0 or, for one file, CC BY-SA 3.0), as listed in
[ATTRIBUTION.md](ATTRIBUTION.md).
