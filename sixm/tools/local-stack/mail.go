package main

// Real transactional email for SIXM (verification codes, support replies).
//
// Configuration is read from the environment, or from mail_auth.json saved by
// the owner at /admin/mail (environment wins):
//
//	SIXM_SMTP_HOST  SMTP server hostname (e.g. smtp.zohomail.com) — unset = no delivery
//	SIXM_SMTP_PORT  SMTP port (587 = STARTTLS, 465 = implicit TLS; default 587)
//	SIXM_SMTP_USER  SMTP login (usually support@nsmultiplayer.com)
//	SIXM_SMTP_PASS  SMTP app password
//	SIXM_MAIL_FROM  From address (default support@nsmultiplayer.com)
//
// When SMTP is not configured, verification codes are still shown in the
// in-app notification and written to the service log for local development —
// but callers are told the truth (mail was NOT sent).

import (
	"crypto/tls"
	"fmt"
	"log"
	"net"
	"net/smtp"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

var (
	mailCfgMu    sync.Mutex
	mailCfgCache smtpSettings
	mailCfgValid bool
)

var emailFormatRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// validEmailAddress does a pragmatic RFC-lite check: one @, non-empty local,
// dotted domain. The code must never silently accept a blank or fake address.
func validEmailAddress(email string) bool {
	email = strings.TrimSpace(email)
	if email == "" || len(email) > 254 || strings.Contains(email, "@users.sixm.local") {
		return false
	}
	return emailFormatRe.MatchString(email)
}

func mailFrom() string {
	if v := strings.TrimSpace(os.Getenv("SIXM_MAIL_FROM")); v != "" {
		return v
	}
	if v := strings.TrimSpace(mailCfg().From); v != "" {
		return v
	}
	return "support@nsmultiplayer.com"
}

func smtpConfigured() bool {
	return strings.TrimSpace(mailCfg().Host) != ""
}

// smtpSettings is the resolved SMTP configuration used by sendMail.
type smtpSettings struct {
	Host, Port, User, Pass, From, Source string
}

// mailCfg resolves SMTP settings: environment variables first, then the
// credentials saved from /admin/mail. The environment is read on every call
// (so it can be set without a restart); only the saved file is cached, and
// resetMailCfg() invalidates that cache.
func mailCfg() smtpSettings {
	var c smtpSettings
	c.Host = strings.TrimSpace(os.Getenv("SIXM_SMTP_HOST"))
	c.Port = strings.TrimSpace(os.Getenv("SIXM_SMTP_PORT"))
	c.User = os.Getenv("SIXM_SMTP_USER")
	c.Pass = os.Getenv("SIXM_SMTP_PASS")
	c.From = strings.TrimSpace(os.Getenv("SIXM_MAIL_FROM"))
	if c.Host != "" {
		c.Source = "environment"
	} else {
		mailCfgMu.Lock()
		if mailCfgValid {
			c = mailCfgCache
			mailCfgMu.Unlock()
			return c
		}
		mailCfgMu.Unlock()
		if st, ok := mailStoreRead(); ok {
			c.Host, c.Port, c.User, c.Pass, c.From = st.Host, st.Port, st.User, st.Pass, st.From
			c.Source = mailStoreFile
		}
		mailCfgMu.Lock()
		mailCfgCache, mailCfgValid = c, true
		mailCfgMu.Unlock()
	}
	if c.Port == "" {
		c.Port = "587"
	}
	if c.From == "" {
		c.From = "support@nsmultiplayer.com"
	}
	return c
}

func resetMailCfg() {
	mailCfgMu.Lock()
	mailCfgValid = false
	mailCfgMu.Unlock()
}

// sendMail delivers one plain-text message through the configured SMTP relay.
// It fails loudly and returns the real error — success is never faked.
func sendMail(to, subject, body string) error {
	cfg := mailCfg()
	host := cfg.Host
	if host == "" {
		return fmt.Errorf("email delivery is not configured — add your SMTP details at /admin/mail")
	}
	port := cfg.Port
	user := cfg.User
	pass := cfg.Pass
	from := mailFrom()

	addr := net.JoinHostPort(host, port)
	var client *smtp.Client
	var err error
	if port == "465" {
		dialer := &net.Dialer{Timeout: 15 * time.Second}
		conn, derr := tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host})
		if derr != nil {
			return derr
		}
		client, err = smtp.NewClient(conn, host)
	} else {
		client, err = smtp.Dial(addr)
	}
	if err != nil {
		return err
	}
	defer client.Close()

	if port != "465" {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(&tls.Config{ServerName: host}); err != nil {
				return err
			}
		}
	}
	if user != "" {
		auth := smtp.PlainAuth("", user, pass, host)
		if ok, _ := client.Extension("AUTH"); ok {
			if err := client.Auth(auth); err != nil {
				return err
			}
		}
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	if err := client.Rcpt(to); err != nil {
		return err
	}
	wc, err := client.Data()
	if err != nil {
		return err
	}
	msg := strings.Join([]string{
		"From: SIXM Support <" + from + ">",
		"To: <" + to + ">",
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"Date: " + time.Now().Format(time.RFC1123Z),
		"",
		body,
	}, "\r\n")
	if _, err := wc.Write([]byte(msg)); err != nil {
		return err
	}
	if err := wc.Close(); err != nil {
		return err
	}
	return client.Quit()
}

// dispatchVerificationEmail emails the 6-digit verification code and reports
// whether the message was actually handed to the mail relay.
func dispatchVerificationEmail(email, username, code string) bool {
	if email == "" {
		return false
	}
	body := "Hi " + username + ",\n\n" +
		"Your 6-digit SIXM email verification code is: " + code + "\n\n" +
		"Enter it at https://nsmultiplayer.com/verify-email to verify " + email + ".\n\n" +
		"If you did not create an SIXM account, you can ignore this email.\n\n" +
		"— SIXM Support (support@nsmultiplayer.com)"
	if err := sendMail(email, "Your SIXM Email Verification Code: "+code, body); err != nil {
		log.Printf("[email-verify] mail to %s for @%s NOT sent (%v) — code for local use: %s", email, username, err, code)
		return false
	}
	log.Printf("[email-verify] verification email sent to %s for @%s", email, username)
	return true
}
