package bridge

import (
	"testing"
)

func mailEnv(t *testing.T, kv ...string) {
	t.Helper()
	for _, k := range []string{"MAIL_MAILER", "MAIL_HOST", "MAIL_PORT", "MAIL_ENCRYPTION", "MAIL_USERNAME", "MAIL_PASSWORD"} {
		t.Setenv(k, "")
	}
	for i := 0; i+1 < len(kv); i += 2 {
		t.Setenv(kv[i], kv[i+1])
	}
}

func TestMailTransportIsThePlatformsSMTPService(t *testing.T) {
	catcher := []string{"MAIL_MAILER", "smtp", "MAIL_HOST", "127.0.0.1", "MAIL_PORT", "2525"}
	cases := []struct {
		name     string
		platform bool
		env      []string
		want     SMTP
		ok       bool
	}{
		{"the catcher: plain SMTP, no login", true, append(catcher, "MAIL_USERNAME", "stale", "MAIL_PASSWORD", "stale"), SMTP{Host: "127.0.0.1", Port: 2525}, true},
		{"the mailer name is case-blind", true, []string{"MAIL_MAILER", "SMTP", "MAIL_HOST", "mail", "MAIL_PORT", "25"}, SMTP{Host: "mail", Port: 25}, true},
		{"STARTTLS keeps the login", true, []string{"MAIL_MAILER", "smtp", "MAIL_HOST", "smtp.example.com", "MAIL_PORT", "587", "MAIL_ENCRYPTION", "tls", "MAIL_USERNAME", "u", "MAIL_PASSWORD", "p"},
			SMTP{Host: "smtp.example.com", Port: 587, StartTLS: true, Username: "u", Password: "p"}, true},
		{"any other value requires STARTTLS, keeping the login", true, append(catcher, "MAIL_ENCRYPTION", "maybe", "MAIL_USERNAME", "u", "MAIL_PASSWORD", "p"),
			SMTP{Host: "127.0.0.1", Port: 2525, StartTLS: true, Username: "u", Password: "p"}, true},
		{"starttls", true, append(catcher, "MAIL_ENCRYPTION", "STARTTLS"), SMTP{Host: "127.0.0.1", Port: 2525, StartTLS: true}, true},
		{"SMTPS", true, []string{"MAIL_MAILER", "smtp", "MAIL_HOST", "smtp.example.com", "MAIL_PORT", "465", "MAIL_ENCRYPTION", "ssl"},
			SMTP{Host: "smtp.example.com", Port: 465, ImplicitTLS: true}, true},
		{"another mailer is the app's own", true, []string{"MAIL_MAILER", "ses", "MAIL_HOST", "h", "MAIL_PORT", "25"}, SMTP{}, false},
		{"no host", true, []string{"MAIL_MAILER", "smtp", "MAIL_PORT", "25"}, SMTP{}, false},
		{"a port that is not one", true, []string{"MAIL_MAILER", "smtp", "MAIL_HOST", "h", "MAIL_PORT", "25a"}, SMTP{}, false},
		{"off the platform", false, catcher, SMTP{}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.platform {
				onPlatform(t)
			} else {
				offPlatform(t)
			}
			mailEnv(t, c.env...)
			got, ok := MailTransport()
			if ok != c.ok || got != c.want {
				t.Fatalf("got %+v %v, want %+v %v", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestAuthIsTheLoginOrNone(t *testing.T) {
	if (SMTP{Host: "127.0.0.1", Port: 2525}).Auth() != nil {
		t.Fatal("a login for the catcher")
	}
	m := SMTP{Host: "smtp.example.com", Port: 587, StartTLS: true, Username: "u", Password: "p"}
	if m.Auth() == nil || m.Addr() != "smtp.example.com:587" {
		t.Fatalf("auth %v addr %s", m.Auth(), m.Addr())
	}
	if got := (SMTP{Host: "::1", Port: 25}).Addr(); got != "[::1]:25" {
		t.Fatalf("addr %s", got)
	}
}
