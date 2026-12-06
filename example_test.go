package bridge_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"

	"go.ske.io/bridge"
)

// Mount the platform's routes on a net/http mux, and wrap the mux with the
// middleware. The routes stay outside any middleware of the app's own.
func Example() {
	slog.SetDefault(slog.New(bridge.LogHandler(nil)))

	jobs := bridge.NewJobs()
	_ = jobs.Define("send-welcome-mail", func(ctx context.Context, job bridge.Job) error {
		var p struct{ UserID int }
		if err := job.Decode(&p); err != nil {
			return err
		}
		slog.InfoContext(ctx, "Sending the welcome mail", "user", p.UserID)
		return nil
	})

	app := http.NewServeMux()
	app.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, "hello")
	})

	root := http.NewServeMux()
	root.Handle(bridge.Prefix, bridge.Handler(bridge.WithJobs(jobs)))
	root.Handle("/", bridge.RequestID()(bridge.Forwarded()(bridge.Maintenance()(app))))

	// http.ListenAndServe(":"+os.Getenv("PORT"), root)
	rec := httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest("GET", "/__ske/health", nil))
	fmt.Println(rec.Code, rec.Body.String())
	// Output: 200 {"status":"ok"}
}

// With a router that mounts sub-handlers (chi's r.Mount, for one), mount the
// bridge's handler at the prefix the same way. Here ServeMux's method and
// wildcard patterns stand in for the router.
func Example_router() {
	r := http.NewServeMux()
	r.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user %s", req.PathValue("id"))
	})
	r.Handle("/__ske/", bridge.Handler()) // chi: r.Mount("/__ske", bridge.Handler())

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/users/7", nil))
	fmt.Println(rec.Body.String())
	// Output: user 7
}

// Wrap does the mounting and the middleware in one call.
func ExampleWrap() {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "hello") })
	handler := bridge.Wrap(mux)
	_ = http.ListenAndServe(":"+os.Getenv("PORT"), handler)
}

// The scheduler command is the app's own: the environment's scheduler
// command setting names it, as `app schedule`.
func ExampleRunSchedule() {
	jobs := bridge.NewJobs()
	schedule := bridge.NewSchedule()
	_ = schedule.Add("prune-sessions", "0 3 * * *", func(ctx context.Context) error {
		return nil // delete expired sessions
	}, bridge.InZone("Europe/Paris"))

	if len(os.Args) > 1 && os.Args[1] == "schedule" {
		if err := bridge.RunSchedule(context.Background(), schedule, bridge.WithJobs(jobs)); err != nil {
			os.Exit(1)
		}
		return
	}
	// ... start the web server
}

func ExampleJobs_Dispatch() {
	jobs := bridge.NewJobs()
	_ = jobs.Define("send-digest", func(ctx context.Context, job bridge.Job) error { return nil })

	id, err := jobs.Dispatch(context.Background(), "send-digest", map[string]int{"user": 7})
	if err != nil {
		slog.Error("The digest could not be queued", bridge.ExceptionKey, err)
	}
	_ = id
}

func ExampleMailTransport() {
	if m, ok := bridge.MailTransport(); ok {
		msg := []byte("Subject: Welcome\r\n\r\nHello!\r\n")
		_ = m.Send(context.Background(), "app@example.com", []string{"user@example.com"}, msg)
	}
}
