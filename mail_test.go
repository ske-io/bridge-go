package bridge

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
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

// fakeSMTP is a server speaking just enough SMTP to take one mail. It
// advertises STARTTLS and AUTH, which a plain transport must not use.
type fakeSMTP struct {
	addr     string
	mu       sync.Mutex
	commands []string
	data     string
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	f := &fakeSMTP{addr: ln.Addr().String()}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		write("220 fake ready")
		inData := false
		var data strings.Builder
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if inData {
				if line == "." {
					inData = false
					f.mu.Lock()
					f.data = data.String()
					f.mu.Unlock()
					write("250 queued")
					continue
				}
				data.WriteString(line + "\n")
				continue
			}
			f.mu.Lock()
			f.commands = append(f.commands, strings.SplitN(line, " ", 2)[0])
			f.mu.Unlock()
			switch strings.ToUpper(strings.SplitN(line, " ", 2)[0]) {
			case "EHLO":
				write("250-fake")
				write("250-STARTTLS")
				write("250 AUTH PLAIN")
			case "DATA":
				inData = true
				write("354 go on")
			case "QUIT":
				write("221 bye")
				return
			default:
				write("250 ok")
			}
		}
	}()
	return f
}

func TestSendDeliversOverPlainSMTPWithoutTLSOrLogin(t *testing.T) {
	f := startFakeSMTP(t)
	host, port, _ := net.SplitHostPort(f.addr)
	onPlatform(t)
	mailEnv(t, "MAIL_MAILER", "smtp", "MAIL_HOST", host, "MAIL_PORT", port)
	m, ok := MailTransport()
	if !ok {
		t.Fatal("no transport")
	}
	msg := []byte("Subject: Hi\r\n\r\nHello\r\n")
	if err := m.Send(context.Background(), "app@example.com", []string{"a@example.com", "b@example.com"}, msg); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	got := strings.Join(f.commands, " ")
	if got != "EHLO MAIL RCPT RCPT DATA QUIT" {
		t.Fatalf("commands %s", got)
	}
	if !strings.Contains(f.data, "Hello") {
		t.Fatalf("data %q", f.data)
	}
}
