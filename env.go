package bridge

import "os"

// getenv is one variable, or "" when it is unset or empty.
func getenv(key string) string {
	return os.Getenv(key)
}

// OnPlatform reports whether this process runs on the platform rather than
// on a developer's machine: the platform sets SKE_PROJECT_TYPE and
// SKE_ENVIRONMENT on every function. Off the platform the package changes
// nothing: its middleware passes requests through untouched, logs stay
// plain text, MailSettings reports no service and Dispatch runs jobs in
// this process.
func OnPlatform() bool {
	return getenv("SKE_PROJECT_TYPE") != "" || getenv("SKE_ENVIRONMENT") != ""
}
