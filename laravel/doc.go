// Package bridgelaravel runs a Laravel Go application (go.laravel.com) on
// SKE with the framework's own jobs and scheduler.
//
// Add the package to the application:
//
//	laravel.Options{
//		Packages: []laravel.Package{bridgelaravel.New()},
//	}
//
// The application then dispatches jobs with the framework's own API
// (queue.Dispatch and the rest). On the platform they go to the
// environment's SQS queues through the framework's sqs connection, and the
// platform delivers them to /__ske/queue, where the framework's worker runs
// each one as queue:work would: its Tries, Backoff, Timeout, middleware,
// chains, batches and Failed hooks apply, and a job failing for good is
// recorded in failed_jobs.
//
// The scheduler is the framework's own: set the environment's scheduler
// command to "app schedule:run" (the binary is app on the platform), and the
// platform runs it every minute.
//
// What the package does on the platform is listed on [Package.Register].
// Off the platform it answers /__ske/health and nothing else changes.
package bridgelaravel
