# SKE Go bridge

Go module `go.ske.io/bridge` (package `bridge`, repo `ske-io/bridge-go`) used by Go web apps. It answers the platform's `/__ske/health` and `/__ske/queue` routes (`Handler`), runs delivered jobs (`Jobs`: `Define`/`Dispatch`, sent to SQS on the platform), and runs the scheduled entries due each minute (`Schedule`, `RunSchedule`, called from the app's own scheduler command). It also provides middleware for request ids, the one trusted proxy hop and maintenance mode (`RequestID`, `Forwarded`, `Maintenance`, all three via `Wrap`), a `log/slog` handler writing the platform's JSON log lines (`LogHandler`, `NewLogHandler`) and the platform's SMTP mail settings (`MailTransport`, returning `SMTP` with `Addr`/`Auth`) and reads the cache key prefix and app secret the platform sets (`CachePrefix`, `AppSecret`), and gives pgx and lib/pq their setting for a transaction pooler when `SKE_DATABASE_PREPARED_STATEMENTS` is false (`DatabasePreparedStatements`, `PgxDatabaseURL`, `PqDatabaseURL`, string handling only: the module never imports a database driver). Each constructor has its own functional-option interface (`HandlerOption`, `MaintenanceOption`, `RunScheduleOption`, `NewJobsOption`, `WrapOption`); shared options (`WithLogger`, `WithJobs`, the maintenance page) implement several. Go 1.26+. The only dependency is the AWS SDK for Go v2 (`config`, `service/sqs`), used on the first dispatch on the platform.

Rules: no package-level mutable state (no package `var`s at all) and no `init()`; a job still running past its grace ends the process unanswered (`handlerConfig.exit`, swapped in tests), never settled; never read `os.Args`; inert off the platform (`OnPlatform`: `SKE_PROJECT_TYPE` or `SKE_ENVIRONMENT` set); errors returned, never panicked; `context.Context` first. The root package's public docs and identifiers stay framework-neutral (the README only points to `laravel/`).

Layout: one package at the root (the Laravel Go package in `laravel/` is described below): `routes.go` (Handler, Wrap), `queue.go` + `runner.go` + `message.go` + `outcome.go` (the queue route's batch policy), `jobs.go` + `local.go` + `sqs.go` (definition, dispatch, off-platform runs), `cron.go` + `schedule.go`, `maintenance.go`, `forwarded.go`, `requestid.go`, `log.go`, `mail.go`, `env.go` (`CachePrefix`, `AppSecret`), `database.go`, `panic.go` (recovery with stacks), `options.go`. Tests are white-box (`package bridge`) through the public API with `httptest`; `example_test.go` holds the runnable examples.

## Laravel Go package

`laravel/` is its own module, `go.ske.io/bridge/laravel` (package `bridgelaravel`, Go 1.27, `go.laravel.com` v0.5.x), so plain `net/http` users never pull the framework. Released by `laravel/vX.Y.Z` tags. It is a framework `Package` (`New`, `Register`) that adapts the framework's own jobs and scheduler, never a parallel system of its own, and uses the root module only through its exported API (`OnPlatform`, `MailTransport`, `MaintenanceActive`, `NewLogHandler`, `Prefix`, `ExceptionKey`, `LevelCritical`): the bridge's internals stay private to it.

- `routes.go`: the internal routes, answered by the first global middleware (ahead of `TrustHosts`, which refuses the platform's loopback host, CORS, maintenance and the routes' 30s timeout).
- `queue.go` + `delivery.go` + `envelope.go` + `wire.go`: each record runs through `queue.Worker.Process` with a recording `queue.Reserved` (never a `queue.Failer`, so `failed_jobs` is written); the worker's Delete/Release become the outcome. `envelope.go` reads the SQS driver's unexported envelope (`payload`, `cached`, `group`, `available_at`); an early `available_at` is sent again through the framework's own `sqsqueue` driver, then deleted. The batch cutoff ends a job's context with `queue.Release(0)` as its cause, so a job cut short (its error wraps the context's) is released, not failed (contract: never terminal failure handling); its outcome says `keeps_tries`, so the adapter sends it again as a new message carrying the tries used; a job still running past the grace (2s: it also covers the worker settling the job) ends the process unanswered (`Package.exit`, swapped in tests).
- `package.go` (Register: default connection `sqs` when `SQS_PREFIX` is set and `QUEUE_CONNECTION` is not, the cache prefix from `SKE_CACHE_PREFIX` read with `os.Getenv` over `CACHE_PREFIX`, proxies), `hosts.go` (`TrustHosts` without hosts of its own gets `SKE_HOSTS` plus `APP_URL`'s host and subdomains), `maintenance.go` (platform maintenance, placed just before the framework's `SpoofMethods`, since the framework has no maintenance mode; `WithMaintenanceExcept` for paths that stay open), `mail.go` (the `smtp` mailer), `log.go` (the platform's JSON lines through `web.LogHandler`).

Tests build a real application (`laravel.New`, `ServeHTTP`) with a recording `sqs` driver for dispatches, SQLite for `failed_jobs`, a fake SMTP server and a fake SQS endpoint. `.github/workflows/laravel-framework.yml` runs them against the latest framework release weekly and on pull requests touching `laravel/`.

## Check

Done means this passes:

```bash
go vet ./... && go test -race ./... && GOOS=linux GOARCH=amd64 go build ./... && GOOS=darwin GOARCH=arm64 go build ./...
cd laravel && go vet ./... && go test -race ./... && GOOS=linux GOARCH=amd64 go build ./... && GOOS=darwin GOARCH=arm64 go build ./...
```

CI (`.github/workflows/tests.yml`) runs vet, the race tests and the linux/amd64, linux/arm64 and darwin/arm64 builds of both modules on pull requests. Commit subjects are plain sentences.
