# SKE Go bridge

Go module `go.ske.io/bridge` (package `bridge`, repo `ske-io/bridge-go`) used by Go web apps. It answers the platform's `/__ske/health` and `/__ske/queue` routes (`Handler`), runs delivered jobs (`Jobs`: `Define`/`Dispatch`, sent to SQS on the platform), and runs the scheduled entries due each minute (`Schedule`, `RunSchedule`, called from the app's own scheduler command). It also provides middleware for request ids, the one trusted proxy hop and maintenance mode (`RequestID`, `Forwarded`, `Maintenance`, all three via `Wrap`), a `log/slog` handler writing the platform's JSON log lines (`LogHandler`, `NewLogHandler`) and the platform's SMTP mail settings (`MailTransport`, returning `SMTP` with `Addr`/`Auth`). Each constructor has its own functional-option interface (`HandlerOption`, `MaintenanceOption`, `RunScheduleOption`, `NewJobsOption`, `WrapOption`); shared options (`WithLogger`, `WithJobs`, the maintenance page) implement several. Go 1.26+. The only dependency is the AWS SDK for Go v2 (`config`, `service/sqs`), used on the first dispatch on the platform.

Rules: no package-level mutable state (no package `var`s at all) and no `init()`; a job still running past its grace ends the process unanswered (`handlerConfig.exit`, swapped in tests), never settled; never read `os.Args`; inert off the platform (`OnPlatform`: `SKE_PROJECT_TYPE` or `SKE_ENVIRONMENT` set); errors returned, never panicked; `context.Context` first. Public docs and identifiers stay framework-neutral.

Layout: one package at the root. `routes.go` (Handler, Wrap), `queue.go` + `runner.go` + `message.go` + `outcome.go` (the queue route's batch policy), `jobs.go` + `local.go` + `sqs.go` (definition, dispatch, off-platform runs), `cron.go` + `schedule.go`, `maintenance.go`, `forwarded.go`, `requestid.go`, `log.go`, `mail.go`, `panic.go` (recovery with stacks), `options.go`. Tests are white-box (`package bridge`) through the public API with `httptest`; `example_test.go` holds the runnable examples.

## Check

Done means this passes:

```bash
go vet ./... && go test -race ./... && GOOS=linux GOARCH=amd64 go build ./... && GOOS=darwin GOARCH=arm64 go build ./...
```

CI (`.github/workflows/tests.yml`) runs vet, the race tests and the linux/amd64, linux/arm64 and darwin/arm64 builds on pull requests. Commit subjects are plain sentences.
