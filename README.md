# go.ske.io/bridge

Runs a Go web application on SKE: it answers the platform's internal routes inside your application, runs the background jobs the platform delivers, and runs the scheduled entries due each minute when the platform's scheduler asks.

Everything is inert off the platform (when neither `SKE_PROJECT_TYPE` nor `SKE_ENVIRONMENT` is set), so the package is safe to use unconditionally. It keeps no global state and never reads `os.Args`: jobs and schedules are values you make and pass in.

For a [Laravel Go](https://go.laravel.com) application, use [`go.ske.io/bridge/laravel`](laravel/README.md) instead: it fits the framework's own jobs, scheduler, mail and logs to the platform, and adds its maintenance mode.

## Install

```bash
go get go.ske.io/bridge
```

Go 1.26 or later. The only dependency is the AWS SDK for Go v2 (`config` and `service/sqs`), used when a job is dispatched on the platform.

## Mount

Your server listens on `PORT`; the platform's entry process forwards requests to it on `127.0.0.1`. Mount the bridge's handler on `/__ske/`, outside any middleware of your own, and wrap your routes with its middleware:

```go
package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"

	"go.ske.io/bridge"
)

func main() {
	slog.SetDefault(slog.New(bridge.LogHandler(nil)))

	jobs := bridge.NewJobs()
	if err := jobs.Define("welcome-email", func(ctx context.Context, job bridge.Job) error {
		return nil // send the mail
	}); err != nil {
		panic(err)
	}

	app := http.NewServeMux()
	app.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "hello")
	})

	root := http.NewServeMux()
	root.Handle(bridge.Prefix, bridge.Handler(bridge.WithJobs(jobs)))
	root.Handle("/", bridge.RequestID()(bridge.Forwarded()(bridge.Maintenance()(app))))

	http.ListenAndServe(":"+os.Getenv("PORT"), root)
}
```

Or in one call, which does the same:

```go
http.ListenAndServe(":"+os.Getenv("PORT"), bridge.Wrap(app, bridge.WithJobs(jobs)))
```

With a router that mounts sub-handlers, mount `bridge.Handler()` at `/__ske` the same way, ahead of authentication, CSRF protection and host checks: they have nothing to say about a request the platform built for itself. The middleware are plain `func(http.Handler) http.Handler`, so they fit any router's middleware chain.

### Routers whose global middleware runs first

Some routers run their global middleware for every request, before any handler mounted on them. Mounted there, the bridge's routes would pass through your authentication or host checks first. Wrap the whole router instead, so the bridge's routes sit ahead of it:

```go
router := newRouter() // your router, with its global middleware
http.ListenAndServe(":"+os.Getenv("PORT"), bridge.Wrap(router, bridge.WithJobs(jobs)))
```

`Wrap` answers `/__ske/*` itself and sends every other request through `RequestID`, `Forwarded` and `Maintenance` to the router.

The middleware read the environment when they are built. Off the platform each returns your handler unchanged, `Wrap` sends only `/__ske/` requests to `bridge.Handler()` and the rest to your router unchanged, and `bridge.Handler()` answers `/__ske/health` and 404 to everything else under the prefix, the queue included.

Each function takes its own option type, so an option that doesn't apply is a compile error: `WithJobs` goes to `Handler`, `Wrap` and `RunSchedule`; `WithMaintenancePage` and `WithMaintenancePageFunc` to `Maintenance` and `Wrap`; `WithSender` to `NewJobs`; `WithLogger` to all of them.

## The platform's routes

- `GET /__ske/health` answers `200 {"status":"ok"}`. It is the readiness check the platform probes before it sends traffic to a new instance, and the one route here that outside traffic may reach.
- `POST /__ske/queue` runs the jobs the platform delivers (see [Jobs](#jobs)). It answers only requests carrying the platform's internal headers: `X-Ske-Internal: true`, which the platform strips from every outside request, and `X-Ske-Internal-Token`, matching the random token the platform gives your app in `SKE_INTERNAL_TOKEN` each time it starts (without that variable the route never answers); anything else gets 404, as does every other path under `/__ske/`. A body larger than a batch can be (16 MiB: ten messages of SQS's largest size, with room for JSON escaping) is refused with 413.

Off the platform the health route still answers, and the queue route answers 404.

Commands and scheduled runs are processes the platform starts in the container; neither has a route.

## Client address and scheme

Your app listens behind the container's entry process, so every connection it sees comes from `127.0.0.1`. The platform forwards each request with `X-Forwarded-For` (the address it saw the request come from), `X-Forwarded-Proto`, `X-Forwarded-Host` and `X-Forwarded-Port`, set on every request, and removes `Forwarded` and `X-Real-IP`.

On the platform, `bridge.Forwarded()` trusts exactly that one hop: it hands your handler a copy of the request whose `RemoteAddr` is the client's IP address (no port, as other Go proxy middleware does), `Host` the host the client asked for and `URL.Scheme` its scheme. `bridge.ClientInfoFrom(r.Context())` gives the whole client: `Address`, `Protocol`, `Host`, `Hostname` and `Port`. Only the last `X-Forwarded-For` entry is read, so a client can't choose its own address by sending the header. Off the platform nothing is changed, because the same headers would be whatever a client sent. If a CDN sits in front of your app, the address is the CDN's, and reading the client from it is your app's own trusted-proxy configuration.

## Maintenance mode

Turn maintenance mode on for an environment in the SKE dashboard. The platform redeploys it with `MAINTENANCE_MODE=true`, and `bridge.Maintenance()` answers every web request `503 Service Unavailable` with your maintenance page, or a minimal page when you have none. Your page is `views/503.html`, else `public/503.html`, from the app's working directory, read once; or name it:

```go
maintenance := bridge.Maintenance(bridge.WithMaintenancePage("templates/maintenance.html"))

// or render it yourself:
maintenance = bridge.Maintenance(bridge.WithMaintenancePageFunc(func(r *http.Request) ([]byte, error) {
	var buf bytes.Buffer
	err := tmpl.ExecuteTemplate(&buf, "maintenance.html", nil)
	return buf.Bytes(), err
}))

root.Handle("/", maintenance(app))
```

A page function that returns an error falls back to the minimal page. The readiness check, queued jobs and commands keep working, and so do requests the platform sends with its internal headers, such as warmup requests. Visitors from the environment's access list are let in too: the platform marks their requests with a header carrying a token only it and your app know. Scheduled entries are skipped, except those marked to run anyway (see [Schedule](#schedule)).

Set `MAINTENANCE_MODE_SECRET` to look at the site while it's down: visiting `https://your-site/<secret>` sets a cookie and redirects to `/`, and that browser is let in for 12 hours. The cookie, `ske_maintenance`, is HTTP-only, `SameSite=Lax`, `Secure` over HTTPS, and signed with the secret, so changing the secret ends every one handed out. Maintenance responses are not cached.

`bridge.MaintenanceActive()` reports whether the environment is in maintenance mode.

## Logs

On the platform `bridge.LogHandler(nil)` is a `log/slog` handler writing each record as one JSON line on stderr, which the logs page reads into level, message, context and exception:

```json
{"message":"Payment failed","level_name":"ERROR","context":{"order":7,"request_id":"…","exception":{"class":"*fmt.wrapError","message":"checkout: card expired","file":"/var/task/pay.go:42","trace":[],"previous":{"class":"*errors.errorString","message":"card expired","file":null,"trace":[]}}},"channel":"app","datetime":"2026-10-28T09:30:00.123+00:00","extra":{}}
```

Off the platform, or with `SKE_LOG_FORMAT=plain`, it is slog's text handler on stderr. `bridge.NewLogHandler(w, opts)` writes the JSON format to any writer, on the platform or not.

```go
slog.SetDefault(slog.New(bridge.LogHandler(nil)))

slog.InfoContext(r.Context(), "Order placed", "order", 7)
slog.ErrorContext(r.Context(), "Payment failed", "order", 7, "err", err)
slog.Log(ctx, bridge.LevelCritical, "Billing is down")

billing := slog.Default().With(bridge.ChannelKey, "billing") // the record's channel
```

- Levels: slog's Debug, Info, Warn and Error are written as `DEBUG`, `INFO`, `WARNING` and `ERROR`; `bridge.LevelNotice`, `LevelCritical`, `LevelAlert` and `LevelEmergency` add the platform's others. A level between two takes the lower name.
- The first attribute whose value is an `error` becomes `context.exception`: its type as `class`, its message, `file` (where it was logged, as `path:line`), `trace` and `previous`, the error it wraps. A Go error carries no stack, so `trace` is empty, except for a panic the bridge recovered (in a job or a scheduled entry): then `file` is where it panicked and `trace` the calls that led there, each `path:line`.
- `ReplaceAttr` in the handler options is called as slog's own handlers call it, for the built-in time, level and message too; `AddSource` is not used.
- The bridge's own records (the `bridge` channel) use `LogHandler` on the platform even if your app never sets slog's default logger; `bridge.WithLogger` sends them elsewhere. A logger given there should write each record before returning, at every level up to CRITICAL: a job that ignores its deadline ends the process right after its CRITICAL record, and a buffered or asynchronous handler would lose it.
- Request ids: Go has no ambient request scope, so a record carries the platform's `X-Request-Id` as `context.request_id` when it is logged with the request's context (`slog.InfoContext(r.Context(), …)`), after `bridge.RequestID()` has run. A job's `ctx` carries the id of the queue request that delivered it. `bridge.RequestIDFrom(ctx)` reads it.

## Mail

When the environment has the platform's mail service attached, the platform runs an SMTP server in the container that catches every mail your app sends, so none reaches a real inbox, and sets `MAIL_MAILER=smtp`, `MAIL_HOST` and `MAIL_PORT` to it. It speaks plain SMTP, with no TLS and no login (`MAIL_ENCRYPTION` is empty).

```go
if m, ok := bridge.MailTransport(); ok {
	err = smtp.SendMail(m.Addr(), m.Auth(), "app@example.com", []string{to}, msg)
} else {
	// your own mail settings
}
```

`MailTransport()` returns the service as an `SMTP` value: `Host`, `Port`, `ImplicitTLS`, `StartTLS`, `Username` and `Password`, for any mail library, with `Addr()` (`host:port`) and `Auth()` (the login as `net/smtp` takes it, nil when there is none) for `net/smtp`. Use it in place of your own settings: the service is attached to keep mail from going out, and your real server would let it out. With `MAIL_ENCRYPTION` empty there is no TLS and no login, whatever `MAIL_USERNAME` says; with `ssl` or `smtps` the client speaks TLS from the first byte, and with any other value it must upgrade with STARTTLS, so a login is never sent in the clear. With TLS the login is kept. `net/smtp`'s `SendMail` upgrades with STARTTLS whenever a server offers it; a library that can turn that off should when neither TLS field is set. Without the service, and off the platform, `ok` is false. Mail your app sends through a provider's API is left to your app.

## Cache keys

A preview or a clone of an environment reaches the same cache store as the environment it was copied from. The platform sets `SKE_CACHE_PREFIX` there (`<environment>:cache:`) so its keys stay apart from the source's, and `bridge.CachePrefix()` returns it, or `""` when the platform sets none: on an environment that is not a preview or a clone, and off the platform. Put it in front of every cache key your app writes. An app that doesn't reads and writes the same cache keys as the environment it was copied from.

go-redis has no option that prefixes every key, so add the prefix where you build keys:

```go
prefix := bridge.CachePrefix()

err := rdb.Set(ctx, prefix+"user:42", value, time.Hour).Err()
val, err := rdb.Get(ctx, prefix+"user:42").Result()
iter := rdb.Scan(ctx, 0, prefix+"user:*", 100).Iterator()
```

## App secret

`bridge.AppSecret()` returns `APP_SECRET`, the secret to sign sessions, cookies and tokens with. The platform sets a random one (base64) in every new environment, and keeps the value when you set it yourself. Every preview and clone gets a fresh one, so sessions and tokens signed in the environment it was copied from are not valid there. Other secrets you set by hand are copied as they are.

```go
secret := bridge.AppSecret()
if secret == "" {
	log.Fatal("APP_SECRET is not set")
}
store := sessions.NewCookieStore([]byte(secret))
```

Off the platform it returns `APP_SECRET` from your environment, or `""` when it is unset; refuse to start without one, as above, and set `APP_SECRET` for local development.

## Database

The platform sets `DATABASE_URL` for the environment's database. When that database is reached through a transaction pooler, it also sets `SKE_DATABASE_PREPARED_STATEMENTS=false`: the pooler runs each transaction on any of its server connections, so a statement prepared under a name on one connection is missing on the next, and queries fail with "prepared statement does not exist" or "already exists". Pass the URL through the helper for your driver, which adds the driver's own setting when the variable is `false` (or `0`, `off`, `no`) and returns the URL unchanged otherwise:

| Driver | Helper | Adds |
|---|---|---|
| pgx (`pgx.Connect`, `pgxpool.New`, `database/sql` through `pgx/v5/stdlib`) | `bridge.PgxDatabaseURL(url string) string` | `default_query_exec_mode=exec` |
| lib/pq | `bridge.PqDatabaseURL(url string) string` | `binary_parameters=yes` |

```go
pool, err := pgxpool.New(ctx, bridge.PgxDatabaseURL(os.Getenv("DATABASE_URL")))

db, err := sql.Open("postgres", bridge.PqDatabaseURL(os.Getenv("DATABASE_URL")))
```

pgx prepares and caches every query under a name by default; `exec` sends each one with the unnamed statement instead. lib/pq names no statement unless you prepare one, but by default it sends a query with parameters in two steps, which the pooler can split across two server connections; `binary_parameters=yes` sends it in one step (it also sends `[]byte` arguments as binary). Use each helper only with its own driver: the other driver passes an unknown setting to the server, which refuses the connection. Both take a URL or a `key=value` string, and keep a value your URL already sets. Statements you prepare yourself (`db.Prepare`, `conn.Prepare`) still get a name, so run each inside a transaction with its queries, or not at all.

For a driver configured in code, `bridge.DatabasePreparedStatements()` is `false` when the platform turned them off:

```go
config, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
if !bridge.DatabasePreparedStatements() {
	config.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeExec
}
```

## Jobs

```go
jobs := bridge.NewJobs()

err := jobs.Define("send-welcome-mail", func(ctx context.Context, job bridge.Job) error {
	var p struct{ UserID int }
	if err := job.Decode(&p); err != nil {
		return err
	}
	return sendWelcomeMail(ctx, p.UserID)
})

id, err := jobs.Dispatch(ctx, "send-welcome-mail", map[string]int{"UserID": 7})
id, err = jobs.Dispatch(ctx, "send-welcome-mail", payload, bridge.Delay(time.Minute), bridge.OnQueue("emails"))
```

A job is a name and a handler. Define your jobs when the app starts, in code both your web server and your scheduler command run, so the process that receives a delivered job knows it; defining one name twice is an error. `Dispatch` returns the job's id once the job is queued. Options: `Delay`, in whole seconds up to 15 minutes, and `OnQueue`, the name of one of the environment's queues.

The handler gets a `ctx` and the `Job`: `ID`, `Name`, `Attempts` (from 1) and `Payload`, the JSON of what was dispatched (`Decode` reads it). The payload travels as JSON in every case, on the platform and off it.

Where the job runs:

- **On the platform**, `Dispatch` sends the job to the environment's SQS queue: `{SQS_PREFIX}/{name}{SQS_SUFFIX}`, where the name is `OnQueue`'s, else `SQS_QUEUE`, else `default`, and a name the environment doesn't list in `SQS_QUEUES` is refused. The region is `AWS_REGION`, else `AWS_DEFAULT_REGION`, and the credentials are the AWS SDK's default chain: the function's role. The platform delivers the message back to your app's `/__ske/queue`, which runs the handler; no worker process runs. `bridge.WithSender` replaces the SQS client, for tests.
- **Off the platform**, `Dispatch` runs the handler in your process, in a goroutine, after the delay, and logs an error it returns. With `SKE_QUEUE_SYNC=1` it runs the handler before `Dispatch` returns, and returns its error, which is what tests want.

The message body is `{"job":"send-welcome-mail","payload":{"UserID":7},"id":"<uuid>"}`; the id is made once by `Dispatch` and stays the same on every delivery, so a handler can use it to do its work only once.

What becomes of a delivered message, with the queue's `tries`, `backoff` and `timeout` settings:

| The job | The message |
|---|---|
| returns nil | acknowledged |
| returns an error or panics, with tries left | delivered again after `backoff` seconds |
| returns an error or panics on its last try | kept in the queue's dead-letter queue |
| runs past its time limit, then returns once its `ctx` is done | as a failure: never acknowledged, even when the handler returns nil |
| is still running a second after its time limit (it ignores its `ctx`) | the process ends; the whole batch is delivered again |
| was not started, or was stopped, because the batch ran out of time | delivered again, with no try used up |
| names a job this app doesn't define, or isn't a job message | kept in the dead-letter queue |
| has been delivered more times than `tries` allows | kept in the dead-letter queue, without running |

`tries` counts every delivery: with `tries: 3` a job runs at most three times. Each job may run for the queue's `timeout` less a margin for reporting back (5 seconds, or half the timeout when that is less), and never past the time the platform gives the whole batch: a job stopped by the batch's time, because earlier jobs in the batch used it, is delivered again with no try used up.

When a job runs out of time its `ctx` is cancelled. Pass `ctx` to the calls that take one (`http.NewRequestWithContext`, `db.QueryContext`) or check `ctx.Err()` between steps, and return. The handler then has a short grace (a second at most, always before the platform's own timeout) to return; the batch is answered only once it has, so a job that's released never keeps running beside its own redelivery. Go can't stop a goroutine from outside, so a handler still running when the grace ends, because it ignores its `ctx`, is stopped with the process: a CRITICAL log line names the job and its message, and the process exits at once without answering any of the batch. Nothing in the batch is acknowledged; the platform counts the invocation as failed, delivers the batch's messages again and starts a fresh instance. That includes the batch's jobs that had already finished: they run again, as any job can, since delivery is at least once. Honour `ctx` to never get there, and keep queues whose jobs may not honour it at the default batch size of 1.

The jobs of a batch run one after another, each within the batch's time, so a larger batch size gives later jobs less time, and those not started in time are delivered again. A job may run more than once (a redelivery after a crash, a release), so a job whose effects must happen once checks its `ID` before acting. The package keeps no record of failed jobs, so every failure is kept in the queue's dead-letter queue, where you can inspect it and send it again.

## Schedule

```go
schedule := bridge.NewSchedule()

err := schedule.Add("prune-sessions", "0 3 * * *", func(ctx context.Context) error {
	return pruneSessions(ctx)
}, bridge.InZone("Europe/Paris"))

err = schedule.Add("send-digest", "*/15 * * * *", func(ctx context.Context) error {
	_, err := jobs.Dispatch(ctx, "send-digest", nil)
	return err
})
```

No timer runs in your app. Once a minute the platform runs the environment's scheduler command; make it your binary with an argument your app handles, such as `app schedule`, and call `RunSchedule` there:

```go
func main() {
	jobs, schedule := setup()
	if len(os.Args) > 1 && os.Args[1] == "schedule" {
		if err := bridge.RunSchedule(context.Background(), schedule, bridge.WithJobs(jobs)); err != nil {
			os.Exit(1)
		}
		return
	}
	// ... start the web server
}
```

`RunSchedule` runs the entries due in that minute one after the other, waits for each to finish, and returns; it returns an error naming every entry that failed (a returned error or a panic), and a failing entry doesn't stop the others. Exit non-zero on an error, so the platform records the run as failed.

An entry's expression has five fields (minute, hour, day of month, month, day of week) or six with seconds first. Fields take `*`, numbers, ranges (`1-5`), steps (`*/15`) and lists, and month and day names (`jan`, `mon-fri`); `@hourly`, `@daily`, `@weekly`, `@monthly`, `@yearly` and the like work too. When both day fields are set, a day matching either is due, as in classic cron. `Add` checks the expression and the time zone when your app starts, so a mistake shows then rather than as a skipped entry.

Due is decided from the minute alone, in the entry's zone (`InZone`; your process's own time zone by default, UTC on the platform unless you set `TZ`):

- The minute is the one the platform scheduled the run for, which it passes as `SKE_SCHEDULED_AT`, so a run that starts late or is retried runs that minute's entries; without it, the clock's.
- Daylight saving time applies in a time zone that has it. When clocks go back, the repeated hour's minutes are due twice; when clocks go forward, the skipped hour never happens. Use `UTC` to avoid both.
- The schedule can't be finer than a minute. An expression matching more than one second of a minute (`*/30 * * * * *`) runs once a minute, with a warning naming the entry.
- A tick delivered twice runs its entries twice, so an entry that must never run twice guards itself.
- Runs don't wait for each other: keep entries short, and have longer work `Dispatch` a job.

While the app is in maintenance mode, entries are skipped unless added with `bridge.EvenInMaintenance()`.

Run off the platform (`go run . schedule` on your machine), the jobs your entries dispatch run in the same process. Given the jobs with `bridge.WithJobs`, `RunSchedule` waits for them, and for the jobs they dispatch in turn, before it returns: at most a minute. A job that fails, finishes after the wait, or would start after it (a long `Delay`) fails the run.

## Commands

Commands from the CLI or the console run as plain processes in the container. Handle them in your binary the way you handle `schedule`; they need nothing from the bridge.

## Local development

Off the platform the bridge changes nothing: run your app as usual (`PORT=8000 go run .`). `bridge.Handler()` answers `/__ske/health` and 404 to the queue, jobs run in your process, and logs are plain text. To see the platform's behaviour, set `SKE_PROJECT_TYPE=go` in the environment, with `MAINTENANCE_MODE=true` and the other variables you want to try.

## Environment

Every process inherits the platform's variables, and the bridge reads them from the process environment. A `.env` loader that leaves variables already set alone (the default for most) cannot replace what the platform set; don't turn on an override option for production.
