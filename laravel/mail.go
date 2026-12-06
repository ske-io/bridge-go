package bridgelaravel

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"

	"go.laravel.com/mail"
	"go.ske.io/bridge"
)

// mailTransport is the smtp mailer: it sends through the environment's mail
// service, as the platform describes it (bridge.MailTransport). The
// framework encodes the message (Email.MIME, which leaves Bcc out of the
// headers); the transport hands it to the server for every To, CC and BCC
// recipient. Plain SMTP is never upgraded: the platform's mail catcher
// speaks it with no TLS and no login. With encryption set, TLS is required
// (from the first byte, or by STARTTLS), and only then is the login sent.
type mailTransport struct {
	smtp bridge.SMTP
}

func (t mailTransport) Send(ctx context.Context, email *mail.Email) error {
	message, err := email.MIME(ctx)
	if err != nil {
		return err
	}
	var recipients []string
	for _, list := range [][]mail.Address{email.To, email.CC, email.BCC} {
		for _, a := range list {
			recipients = append(recipients, a.Email)
		}
	}
	if len(recipients) == 0 {
		return errors.New("bridgelaravel: the email has no recipients")
	}

	conn, err := t.dial(ctx)
	if err != nil {
		return fmt.Errorf("bridgelaravel: couldn't reach the mail server %s: %w", t.smtp.Addr(), err)
	}
	// The SMTP client takes no context: a deadline bounds the connection,
	// and cancelling closes it.
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	if err := t.send(conn, email.From.Email, recipients, message); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("bridgelaravel: sending the email to %s stopped: %w", t.smtp.Addr(), context.Cause(ctx))
		}
		return fmt.Errorf("bridgelaravel: the mail server %s refused the email: %w", t.smtp.Addr(), err)
	}
	return nil
}

func (t mailTransport) dial(ctx context.Context) (net.Conn, error) {
	if t.smtp.ImplicitTLS {
		d := tls.Dialer{Config: &tls.Config{ServerName: t.smtp.Host}}
		return d.DialContext(ctx, "tcp", t.smtp.Addr())
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", t.smtp.Addr())
}

func (t mailTransport) send(conn net.Conn, from string, recipients []string, message []byte) error {
	c, err := smtp.NewClient(conn, t.smtp.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer c.Close()
	if t.smtp.StartTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the server doesn't offer STARTTLS, which MAIL_ENCRYPTION asks for")
		}
		if err := c.StartTLS(&tls.Config{ServerName: t.smtp.Host}); err != nil {
			return err
		}
	}
	if auth := t.smtp.Auth(); auth != nil {
		if err := c.Auth(auth); err != nil {
			return err
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, to := range recipients {
		if err := c.Rcpt(to); err != nil {
			return err
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(message); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
