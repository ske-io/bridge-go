package bridgelaravel

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.laravel.com/mail"
)

// smtpServer is a plain SMTP server that keeps one session's commands and
// message. It offers STARTTLS, which a client for the platform's catcher
// must not take.
type smtpServer struct {
	addr     string
	mu       sync.Mutex
	commands []string
	data     string
	done     chan struct{}
}

func newSMTPServer(t *testing.T) *smtpServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	s := &smtpServer{addr: ln.Addr().String(), done: make(chan struct{})}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		defer close(s.done)
		r, w := bufio.NewReader(conn), conn
		reply := func(line string) { _, _ = w.Write([]byte(line + "\r\n")) }
		reply("220 catcher ready")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			s.mu.Lock()
			s.commands = append(s.commands, line)
			s.mu.Unlock()
			switch verb := strings.ToUpper(strings.SplitN(line, " ", 2)[0]); verb {
			case "EHLO":
				reply("250-catcher")
				reply("250 STARTTLS")
			case "DATA":
				reply("354 go ahead")
				var data strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if l == ".\r\n" {
						break
					}
					data.WriteString(l)
				}
				s.mu.Lock()
				s.data = data.String()
				s.mu.Unlock()
				reply("250 kept")
			case "QUIT":
				reply("221 bye")
				return
			case "STARTTLS":
				reply("454 not here")
			default:
				reply("250 ok")
			}
		}
	}()
	return s
}

type welcomeMail struct{}

func (welcomeMail) Build(context.Context) mail.Message {
	return mail.Message{
		From:    mail.Addr("app@example.com"),
		To:      []mail.Address{mail.Addr("ada@example.com", "Ada")},
		BCC:     []mail.Address{mail.Addr("audit@example.com")},
		Subject: "Welcome",
		Text:    "Hello Ada",
	}
}

func TestMailGoesThroughThePlatformsSMTPService(t *testing.T) {
	server := newSMTPServer(t)
	host, port, _ := net.SplitHostPort(server.addr)
	onPlatform(t)
	t.Setenv("MAIL_MAILER", "smtp")
	t.Setenv("MAIL_HOST", host)
	t.Setenv("MAIL_PORT", port)
	t.Setenv("MAIL_ENCRYPTION", "")
	app := newApp(t, map[string]string{"MAIL_MAILER": "smtp"}, laravelOptions())

	if err := mail.Send(app.Context(t.Context()), welcomeMail{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-server.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the mail server got no complete session")
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	all := strings.Join(server.commands, "\n")
	for _, want := range []string{"MAIL FROM:<app@example.com>", "RCPT TO:<ada@example.com>", "RCPT TO:<audit@example.com>"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in %q", want, all)
		}
	}
	if strings.Contains(all, "STARTTLS") || strings.Contains(all, "AUTH") {
		t.Errorf("the catcher is plain SMTP with no login: %q", all)
	}
	if !strings.Contains(server.data, "Subject: Welcome") || !strings.Contains(server.data, "Hello Ada") || strings.Contains(strings.ToLower(server.data), "bcc:") {
		t.Errorf("message:\n%s", server.data)
	}
}

func TestNoSMTPMailerOffThePlatform(t *testing.T) {
	t.Setenv("MAIL_MAILER", "smtp")
	t.Setenv("MAIL_HOST", "127.0.0.1")
	t.Setenv("MAIL_PORT", strconv.Itoa(2525))
	app := newApp(t, nil, laravelOptions())
	// The framework panics for a mailer name it doesn't have.
	defer func() {
		if recover() == nil {
			t.Fatal("an smtp mailer exists off the platform")
		}
	}()
	_ = mail.Use("smtp").Send(app.Context(t.Context()), welcomeMail{})
}
