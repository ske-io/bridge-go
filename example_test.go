package bridge_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"os"

	"go.ske.io/bridge"
)

// Mount the platform's routes on a net/http mux, and wrap the app's routes
// with the middleware. The platform's routes stay outside any middleware of
// the app's own.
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
		fmt.Fprint(w, "hello")
	})

	root := http.NewServeMux()
	root.Handle(bridge.Prefix, bridge.Handler(bridge.WithJobs(jobs)))
	root.Handle("/", bridge.RequestID()(bridge.Forwarded()(bridge.Maintenance()(app))))

	// http.ListenAndServe(":"+os.Getenv("PORT"), root)
	rec := httptest.NewRecorder()
	root.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	fmt.Println(rec.Code, rec.Body.String())
	// Output: 200 hello
}

// A router that mounts sub-handlers takes the bridge's handler at the
// prefix the same way. Here ServeMux's method and wildcard patterns stand in
// for such a router.
func Example_router() {
	r := http.NewServeMux()
	r.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprintf(w, "user %s", req.PathValue("id"))
	})
	r.Handle(bridge.Prefix, bridge.Handler())

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest("GET", "/users/7", nil))
	fmt.Println(rec.Body.String())
	// Output: user 7
}

// Wrap puts the bridge in front of the whole router: its routes are
// answered before any of the router's global middleware runs.
func ExampleWrap() {
	router := http.NewServeMux()
	router.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "hello") })
	_ = http.ListenAndServe(":"+os.Getenv("PORT"), bridge.Wrap(router))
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
		_ = smtp.SendMail(m.Addr(), m.Auth(), "app@example.com", []string{"user@example.com"}, msg)
	}
}

func ExampleCachePrefix() {
	// Every cache key the app writes starts with the environment's prefix,
	// so a preview or a clone keeps its keys apart from the source's.
	key := bridge.CachePrefix() + "user:42"
	_ = key
}

func ExampleAppSecret() {
	secret := bridge.AppSecret()
	if secret == "" {
		slog.Error("APP_SECRET is not set")
		os.Exit(1)
	}
	_ = []byte(secret) // sign sessions, cookies and tokens with it
}

func ExampleDatabasePreparedStatements() {
	// The platform sets this when the database is reached through a
	// transaction pooler.
	os.Setenv("SKE_DATABASE_PREPARED_STATEMENTS", "false")
	defer os.Unsetenv("SKE_DATABASE_PREPARED_STATEMENTS")

	fmt.Println(bridge.DatabasePreparedStatements())
	// Output: false
}

func ExamplePgxDatabaseURL() {
	os.Setenv("SKE_DATABASE_PREPARED_STATEMENTS", "false")
	defer os.Unsetenv("SKE_DATABASE_PREPARED_STATEMENTS")

	// pgxpool.New(ctx, bridge.PgxDatabaseURL(os.Getenv("DATABASE_URL")))
	fmt.Println(bridge.PgxDatabaseURL("postgresql://app:secret@db.example.com:6543/app?sslmode=require"))
	// Output: postgresql://app:secret@db.example.com:6543/app?sslmode=require&default_query_exec_mode=exec
}

func ExamplePqDatabaseURL() {
	os.Setenv("SKE_DATABASE_PREPARED_STATEMENTS", "false")
	defer os.Unsetenv("SKE_DATABASE_PREPARED_STATEMENTS")

	// sql.Open("postgres", bridge.PqDatabaseURL(os.Getenv("DATABASE_URL")))
	fmt.Println(bridge.PqDatabaseURL("postgresql://app:secret@db.example.com:6543/app?sslmode=require"))
	// Output: postgresql://app:secret@db.example.com:6543/app?sslmode=require&binary_parameters=yes
}
