package bridge

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// SMTP is the platform's mail service, as an SMTP client needs it.
//
// When a mail service is attached to the environment, the platform sets
// MAIL_MAILER=smtp, MAIL_HOST and MAIL_PORT. The catching service runs an
// SMTP server inside the container that keeps every mail the application
// sends from reaching a real inbox. It speaks plain SMTP, with no TLS and
// no login, which MAIL_ENCRYPTION being empty says. These settings replace
// the application's own on the platform: the service is attached to keep
// mail from going out, and the application's real server would let it out.
type SMTP struct {
	Host string
	Port int
	// ImplicitTLS is TLS from the first byte (SMTPS, MAIL_ENCRYPTION=ssl).
	ImplicitTLS bool
	// StartTLS requires an upgrade with STARTTLS before sending
	// (MAIL_ENCRYPTION=tls).
	StartTLS bool
	// Username and Password are the login, kept only with encryption.
	Username, Password string
}

// MailTransport is the platform's SMTP service, when the environment has
// one: on the platform, with MAIL_MAILER=smtp and MAIL_HOST and MAIL_PORT
// set. Use its fields with any mail library, or send with [SMTP.Send]:
//
//	if m, ok := bridge.MailTransport(); ok {
//		err = m.Send(ctx, from, to, msg)
//	}
//
// Mail the application sends through a provider's API is left to it.
func MailTransport() (SMTP, bool) {
	if !OnPlatform() || !strings.EqualFold(getenv("MAIL_MAILER"), "smtp") {
		return SMTP{}, false
	}
	host, portText := getenv("MAIL_HOST"), getenv("MAIL_PORT")
	port, err := strconv.Atoi(portText)
	if host == "" || err != nil || port <= 0 || port > 65535 || strings.ContainsAny(portText, "+-") {
		return SMTP{}, false
	}
	m := SMTP{Host: host, Port: port}
	switch strings.ToLower(getenv("MAIL_ENCRYPTION")) {
	case "":
		return m, true
	case "ssl", "smtps":
		m.ImplicitTLS = true
	default:
		m.StartTLS = true
	}
	m.Username, m.Password = getenv("MAIL_USERNAME"), getenv("MAIL_PASSWORD")
	return m, true
}

// Addr is host:port, as net/smtp and most mail libraries take it.
func (m SMTP) Addr() string {
	return net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
}

// Send sends msg, a complete message with its headers, from from to every
// address in to, with net/smtp. Without encryption it neither upgrades with
// STARTTLS nor logs in, even when the server offers both.
func (m SMTP) Send(ctx context.Context, from string, to []string, msg []byte) error {
	if len(to) == 0 {
		return errors.New("bridge: a mail needs a recipient")
	}
	dialer := &net.Dialer{Timeout: 30 * time.Second}
	var conn net.Conn
	var err error
	if m.ImplicitTLS {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: m.Host}}).DialContext(ctx, "tcp", m.Addr())
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", m.Addr())
	}
	if err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	c, err := smtp.NewClient(conn, m.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()

	if m.StartTLS {
		if err := c.StartTLS(&tls.Config{ServerName: m.Host}); err != nil {
			return err
		}
	}
	if (m.StartTLS || m.ImplicitTLS) && m.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", m.Username, m.Password, m.Host)); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
