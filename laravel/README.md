# go.ske.io/bridge/laravel

Runs a [Laravel Go](https://go.laravel.com) application on SKE with the framework's own jobs and scheduler.

## Install

```bash
go get go.ske.io/bridge/laravel
```

Go 1.27 or later, and `go.laravel.com` v0.4.x. The framework is in beta: each new release is tested before this package supports it.

## Add the package

```go
import bridgelaravel "go.ske.io/bridge/laravel"

laravel.Options{
	Packages: []laravel.Package{bridgelaravel.New()},
	// ...
}
```

That is all the wiring. Off the platform the package answers `/__ske/health` and changes nothing else.

## Jobs

Dispatch jobs with the framework's own API:

```go
queue.Dispatch(r, mails.SendWelcome{UserID: user.ID})
```

When the environment has queues (`SQS_PREFIX` is set), `sqs` becomes the default queue connection, unless the environment sets `QUEUE_CONNECTION` in its variables on the platform (a value in a `.env` file doesn't count). The platform delivers each message to `/__ske/queue`, where the framework's worker runs it as `queue:work` would: the job's `Tries`, `Backoff`, `Timeout`, middleware, chains, batches and `Failed` method all apply.

- A job that succeeds, or deletes itself, is acknowledged.
- A job that fails with tries left, or releases itself, is delivered again after its backoff or delay.
- A job that fails for good runs its `Failed` method and is recorded in `failed_jobs`, as with `queue:work`. Without a database to record it in, the platform keeps the message in the queue's dead-letter queue.

A job still running when its batch runs out of time has its context cancelled. If it stops with the context's error (wrapped or not) it is put back rather than failed, without its `Failed` hooks, and runs again in a later delivery. The platform still counts that delivery as an attempt, so a job cut short on its last try fails for good when it comes back. A job that ignores its context past that point ends the process, and the platform delivers the batch again. The job's own `Timeout` still makes a failed attempt, as with `queue:work`. Set the environment's queue tries at least as high as your jobs' `Tries`, since the queue's dead-letter policy counts deliveries too.

Large payloads kept in the cache (`SQS_OVERFLOW_ENABLED`) and jobs delayed by more than SQS's 15 minutes work as they do with the framework's own SQS driver.

Unique jobs (`Unique`, `UniqueFor`) and debounced ones are tracked in the default cache store, so use one every instance shares, such as Redis or the database, not `memory` or `file`.

## Scheduler

Use the framework's scheduler. Set the environment's scheduler command to:

```
app schedule:run
```

The platform runs it every minute, and it runs the tasks due in that minute.

## Cache and app key

When the platform gives the environment its own cache key prefix (`SKE_CACHE_PREFIX`, set on previews and clones), the package makes it the framework's cache prefix, in place of `CACHE_PREFIX`, so the copy doesn't read or write the cache keys of the environment it was copied from.

Previews and clones get a fresh `APP_SECRET`, but the framework encrypts cookies and sessions with `APP_KEY`, which is copied from the source like your other variables. If sessions must not carry over, set a new `APP_KEY` on the preview or clone.

## Mail

When the environment has a mail service, the platform sets `MAIL_MAILER=smtp`, and the package adds an `smtp` mailer that sends through it.

## Logs

The application's log records are written to stderr as the platform's JSON lines, with the request's id, so the logs page shows their level and context. `LOG_LEVEL` still applies. Set `SKE_LOG_FORMAT=plain` to keep the framework's own channels.

## Maintenance mode

Turn maintenance mode on from the dashboard. Visitors then get your application's 503 error page. Set `MAINTENANCE_MODE_SECRET` to look at the site while it is down: visiting `/<secret>` lets that browser in for 12 hours. Addresses on the environment's access list get through as well.

To keep paths open during maintenance mode, such as webhooks, give them to the package:

```go
bridgelaravel.New(bridgelaravel.WithMaintenanceExcept("webhooks/*"))
```

## Behind the platform

The platform's entry process is trusted as the one proxy in front of the application, so `X-Forwarded-*` headers give the client's address and scheme. The platform's internal routes (`/__ske/`) are answered before the application's global middleware, including its host checks.

The environment answers on more hosts than `APP_URL` names: its own platform host and each custom domain. The package gives the framework's `TrustHosts` all of them, from `SKE_HOSTS`, alongside `APP_URL`'s host and its subdomains. Hosts you set yourself, with `m.Replace(middleware.TrustHosts{Hosts: ...})` in your `Middleware` option, replace that list.
