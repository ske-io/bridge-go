package bridge

import "testing"

func TestDatabasePreparedStatementsIsFalseOnlyWhenTheVariableSaysSo(t *testing.T) {
	unsetenv(t, "SKE_DATABASE_PREPARED_STATEMENTS")
	if !DatabasePreparedStatements() {
		t.Fatal("DatabasePreparedStatements() = false unset, want true")
	}

	for value, want := range map[string]bool{
		"false": false, "0": false, "off": false, "no": false, " FALSE ": false, "Off": false,
		"true": true, "1": true, "on": true, "yes": true, "": true, "maybe": true,
	} {
		t.Setenv("SKE_DATABASE_PREPARED_STATEMENTS", value)
		if got := DatabasePreparedStatements(); got != want {
			t.Errorf("DatabasePreparedStatements() = %v for %q, want %v", got, value, want)
		}
	}
}

func TestDatabaseURLHelpersAddTheDriversSettingWhenPreparesAreOff(t *testing.T) {
	t.Setenv("SKE_DATABASE_PREPARED_STATEMENTS", "false")

	for in, want := range map[string]string{
		"postgres://u:p%2F@h:6543/db":                             "postgres://u:p%2F@h:6543/db?default_query_exec_mode=exec",
		"postgresql://u:p@h/db?sslmode=require":                   "postgresql://u:p@h/db?sslmode=require&default_query_exec_mode=exec",
		"postgres://u:p@h/db?":                                    "postgres://u:p@h/db?default_query_exec_mode=exec",
		"postgres://u:p@h/db?sslmode=require#x":                   "postgres://u:p@h/db?sslmode=require&default_query_exec_mode=exec#x",
		"postgres://h/db?default_query_exec_mode=simple_protocol": "postgres://h/db?default_query_exec_mode=simple_protocol",
		"host=h dbname=db":                                        "host=h dbname=db default_query_exec_mode=exec",
		"host=h default_query_exec_mode=cache_describe":           "host=h default_query_exec_mode=cache_describe",
		"": "",
	} {
		if got := PgxDatabaseURL(in); got != want {
			t.Errorf("PgxDatabaseURL(%q) = %q, want %q", in, got, want)
		}
	}

	if got := PqDatabaseURL("postgres://u:p@h/db?sslmode=require"); got != "postgres://u:p@h/db?sslmode=require&binary_parameters=yes" {
		t.Errorf("PqDatabaseURL() = %q, want binary_parameters=yes added", got)
	}
	if got := PqDatabaseURL("postgres://h/db?binary_parameters=no"); got != "postgres://h/db?binary_parameters=no" {
		t.Errorf("PqDatabaseURL() = %q, want the application's own binary_parameters kept", got)
	}
}

func TestDatabaseURLHelpersChangeNothingWhenPreparesAreOn(t *testing.T) {
	const in = "postgres://u:p%40@h:5432/db?sslmode=require"

	unsetenv(t, "SKE_DATABASE_PREPARED_STATEMENTS")
	if got := PgxDatabaseURL(in); got != in {
		t.Errorf("PgxDatabaseURL() = %q unset, want it unchanged", got)
	}

	t.Setenv("SKE_DATABASE_PREPARED_STATEMENTS", "true")
	if got := PqDatabaseURL(in); got != in {
		t.Errorf("PqDatabaseURL() = %q with true, want it unchanged", got)
	}
}
