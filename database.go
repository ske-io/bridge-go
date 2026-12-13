package bridge

import (
	"net/url"
	"os"
	"strings"
)

// DatabasePreparedStatements reports whether the database lets the
// application keep named prepared statements on a connection. It is false
// when SKE_DATABASE_PREPARED_STATEMENTS is false, 0, off or no (any case),
// which the platform sets when the database is reached through a transaction
// pooler: the pooler hands each transaction to any of its server
// connections, so a statement prepared on one is missing on the next. It is
// true when the variable is unset, empty or anything else.
//
// PgxDatabaseURL and PqDatabaseURL apply it to a connection string; use it
// directly for a driver configured in code.
func DatabasePreparedStatements() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SKE_DATABASE_PREPARED_STATEMENTS"))) {
	case "false", "0", "off", "no":
		return false
	}
	return true
}

// PgxDatabaseURL is databaseURL as pgx (github.com/jackc/pgx/v5, and
// database/sql through pgx/v5/stdlib) needs it: with
// default_query_exec_mode=exec added when DatabasePreparedStatements is
// false, so each query is sent with the unnamed statement in one round trip
// instead of being prepared and cached under a name. Otherwise, and when the
// string is empty or already sets default_query_exec_mode, it is returned
// unchanged:
//
//	pool, err := pgxpool.New(ctx, bridge.PgxDatabaseURL(os.Getenv("DATABASE_URL")))
//
// The setting is pgx's own: another driver would send it to the server,
// which refuses it. See withDatabaseSetting for the strings it reads.
func PgxDatabaseURL(databaseURL string) string {
	return withDatabaseSetting(databaseURL, "default_query_exec_mode", "exec")
}

// PqDatabaseURL is databaseURL as lib/pq (github.com/lib/pq) needs it: with
// binary_parameters=yes added when DatabasePreparedStatements is false.
// lib/pq never names a statement unless the application prepares one, but
// by default it sends a query with parameters in two steps, and a
// transaction pooler can run the second on another server connection;
// binary_parameters sends both in one. Otherwise, and when the string is
// empty or already sets binary_parameters, it is returned unchanged:
//
//	db, err := sql.Open("postgres", bridge.PqDatabaseURL(os.Getenv("DATABASE_URL")))
//
// The setting is lib/pq's own: another driver would send it to the server,
// which refuses it. See withDatabaseSetting for the strings it reads.
func PqDatabaseURL(databaseURL string) string {
	return withDatabaseSetting(databaseURL, "binary_parameters", "yes")
}

// withDatabaseSetting adds key=value to a connection string when named
// prepared statements are off and the string does not set key already. The
// rest of the string is kept byte for byte.
//
// A URL (postgres:// or postgresql://) must have "?", "#" and "/" in its
// user and password percent-encoded, as the platform's DATABASE_URL has:
// the query is what follows the first "?" and ends at the first "#". A
// key=value string is split on white space, so the key is taken as set when
// it starts a field, even inside a quoted value, and a value ending in a
// backslash that escapes the separating space is not read as libpq does.
func withDatabaseSetting(databaseURL, key, value string) string {
	if databaseURL == "" || DatabasePreparedStatements() {
		return databaseURL
	}

	if !strings.HasPrefix(databaseURL, "postgres://") && !strings.HasPrefix(databaseURL, "postgresql://") {
		for _, field := range strings.Fields(databaseURL) {
			if name, _, _ := strings.Cut(field, "="); strings.TrimSpace(name) == key {
				return databaseURL
			}
		}
		return databaseURL + " " + key + "=" + value
	}

	withoutFragment, fragment, hasFragment := strings.Cut(databaseURL, "#")
	_, query, hasQuery := strings.Cut(withoutFragment, "?")
	// ParseQuery keeps the settings it reads when another one is malformed
	// (a ";" in it, say), so the application's own setting is still seen.
	if values, _ := url.ParseQuery(query); values.Has(key) {
		return databaseURL
	}

	result := withoutFragment
	switch {
	case !hasQuery:
		result += "?"
	case query != "" && !strings.HasSuffix(query, "&"):
		result += "&"
	}
	result += key + "=" + value
	if hasFragment {
		result += "#" + fragment
	}
	return result
}
