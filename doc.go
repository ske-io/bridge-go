// Package bridge runs a Go web application on SKE: it answers the
// platform's internal routes inside the application, runs the background
// jobs the platform delivers, and runs the scheduled entries due each minute
// when the platform's scheduler asks.
//
// Everything is inert off the platform (when neither SKE_PROJECT_TYPE nor
// SKE_ENVIRONMENT is set): [Handler] answers nothing, the middleware and
// [Wrap] return the application's handler unchanged, logs stay plain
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
//
// The package keeps no global state: jobs and schedules are values the
// application makes and passes in, and it never reads os.Args.
package bridge
