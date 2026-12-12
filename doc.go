// Package bridge runs a Go web application on SKE: it answers the
// platform's internal routes inside the application, runs the background
// jobs the platform delivers, and runs the scheduled entries due each minute
// when the platform's scheduler asks.
//
// Everything is inert off the platform (when neither SKE_PROJECT_TYPE nor
// SKE_ENVIRONMENT is set): [Handler] answers only its health route, the
// middleware return the application's handler unchanged, [Wrap] sends only
// the prefix to Handler and the rest unchanged to the application, logs stay plain
// text, [MailTransport] reports no service and [Jobs.Dispatch] runs jobs in
// this process. The package is safe to use
// unconditionally.
//
// The pieces, each usable alone:
//
//   - [Handler] answers /__ske/health and /__ske/queue; mount it on [Prefix].
//   - [RequestID], [Forwarded] and [Maintenance] are middleware; [Wrap]
//     applies all three and mounts [Handler] in one call.
//   - [Jobs] defines jobs and dispatches them; [Schedule] and
//     [RunSchedule] run scheduled entries from the app's own command.
//   - [LogHandler] is a log/slog handler writing the platform's JSON lines.
//   - [MailTransport] is the platform's SMTP service.
//   - [CachePrefix] and [AppSecret] are the cache key prefix and the signing
//     secret the platform sets.
//
// The package keeps no global state: jobs and schedules are values the
// application makes and passes in, and it never reads os.Args.
package bridge
