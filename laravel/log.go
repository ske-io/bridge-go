package bridgelaravel

import (
	"log/slog"
	"os"
	"strings"

	"go.laravel.com"
	"go.laravel.com/web"
	"go.ske.io/bridge"
)

// registerLogs writes the application's log records to stderr as the
// platform's JSON lines, in place of the framework's channels, unless
// SKE_LOG_FORMAT=plain keeps those. The framework's own enrichment stays:
// each record carries the request id the platform gave the request (as
// context.request_id), and the command, job or scheduled task it was logged
// from. The configured LOG_LEVEL holds, and its per-package levels.
func (p *Package) registerLogs(app *laravel.Registrar) {
	if strings.EqualFold(os.Getenv("SKE_LOG_FORMAT"), "plain") {
		return
	}
	level := app.Config().Log.Level
	for _, l := range app.Config().Log.Levels {
		level = min(level, l)
	}
	app.LogHandler(func(slog.Handler) slog.Handler {
		return web.LogHandler(bridge.NewLogHandler(p.stderr, &slog.HandlerOptions{Level: level}))
	})
}

// logger is the package's own logger, for what happens around the jobs it
// runs: the platform's JSON lines on stderr, written directly, so a
// CRITICAL line right before the process ends is never lost to a
// buffering channel.
func (p *Package) logger() *slog.Logger {
	return slog.New(web.LogHandler(bridge.NewLogHandler(p.stderr, nil)))
}
