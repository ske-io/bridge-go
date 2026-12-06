package bridge

import (
	"net"
	"net/smtp"
	"os"
	"strconv"
	"strings"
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
	// ImplicitTLS is TLS from the first byte (SMTPS: MAIL_ENCRYPTION ssl
	// or smtps).
	ImplicitTLS bool
	// StartTLS requires an upgrade with STARTTLS before sending
	// (MAIL_ENCRYPTION set to anything but empty, ssl or smtps).
	StartTLS bool
	// Username and Password are the login, kept only with encryption.
	Username, Password string
}

// MailTransport is the platform's SMTP service, when the environment has
// one: on the platform, with MAIL_MAILER=smtp and MAIL_HOST and MAIL_PORT
// set. Hand its fields to any mail library, or use it with net/smtp:
//
//	if m, ok := bridge.MailTransport(); ok {
//		err = smtp.SendMail(m.Addr(), m.Auth(), from, to, msg)
//	}
//
// MAIL_ENCRYPTION empty is plain SMTP with no login, whatever MAIL_USERNAME
// says: the platform's mail catcher sets it so. ssl or smtps is TLS from the
// first byte; any other value requires STARTTLS, so a login is never sent
// in the clear. Note that
// net/smtp's SendMail upgrades with STARTTLS whenever the server offers it;
// a library that can turn that off should, when neither TLS field is set.
// Mail the application sends through a provider's API is left to it.
func MailTransport() (SMTP, bool) {
	if !OnPlatform() || !strings.EqualFold(os.Getenv("MAIL_MAILER"), "smtp") {
		return SMTP{}, false
	}
	host, portText := os.Getenv("MAIL_HOST"), os.Getenv("MAIL_PORT")
	port, err := strconv.Atoi(portText)
	if host == "" || err != nil || port <= 0 || port > 65535 || strings.ContainsAny(portText, "+-") {
		return SMTP{}, false
	}
	m := SMTP{Host: host, Port: port}
	switch strings.ToLower(os.Getenv("MAIL_ENCRYPTION")) {
	case "":
		return m, true
	case "ssl", "smtps":
		m.ImplicitTLS = true
	default:
		m.StartTLS = true
	}
	m.Username, m.Password = os.Getenv("MAIL_USERNAME"), os.Getenv("MAIL_PASSWORD")
	return m, true
}

// Addr is host:port, as net/smtp and most mail libraries take it.
func (m SMTP) Addr() string {
	return net.JoinHostPort(m.Host, strconv.Itoa(m.Port))
}

// Auth is the login as net/smtp takes it (PLAIN), or nil when there is
// none: always for the catching service.
func (m SMTP) Auth() smtp.Auth {
	if m.Username == "" {
		return nil
	}
	return smtp.PlainAuth("", m.Username, m.Password, m.Host)
}
