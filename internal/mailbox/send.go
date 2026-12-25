//go:build !ios && !android

package mailbox

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	gomail "github.com/emersion/go-message/mail"
)

const sendTimeout = 2 * time.Minute

// Draft is a mail to send.
type Draft struct {
	To, Cc, Bcc []string
	Subject     string
	Text        string
	Files       []File
	// Answers is the mail it replies to, nil for none.
	Answers *Mail
}

// Send sends a mail from an account.
func Send(ctx context.Context, a Account, d Draft) error {
	raw, to, err := compose(a.Address, d, time.Now())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	addr := net.JoinHostPort(a.SMTPHost, strconv.Itoa(a.SMTPPort))
	secure := secured(a.SMTPHost)
	dialer := &net.Dialer{Timeout: connectTimeout}
	var c net.Conn
	if a.SMTPPort == 465 {
		c, err = (&tls.Dialer{NetDialer: dialer, Config: secure}).DialContext(ctx, "tcp", addr)
	} else {
		c, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("connect to %s: %w", a.SMTPHost, err)
	}
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	client, err := smtp.NewClient(c, a.SMTPHost)
	if err != nil {
		_ = c.Close()
		return fmt.Errorf("connect to %s: %w", a.SMTPHost, err)
	}
	defer client.Close()
	if a.SMTPPort != 465 {
		if err := client.StartTLS(secure); err != nil {
			return fmt.Errorf("secure the connection to %s: %w", a.SMTPHost, err)
		}
	}
	if err := client.Auth(smtp.PlainAuth("", a.user(), a.Password, a.SMTPHost)); err != nil {
		return ErrSignIn
	}
	if err := client.Mail(a.Address); err != nil {
		return err
	}
	for _, one := range to {
		if err := client.Rcpt(one); err != nil {
			return fmt.Errorf("%s: %w", one, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	_ = client.Quit()
	return nil
}

// compose writes a draft as a message, and lists everyone who gets it.
func compose(from string, d Draft, now time.Time) (raw []byte, to []string, err error) {
	if d.Answers != nil {
		if len(d.To) == 0 {
			if d.To = d.Answers.replyTo; len(d.To) == 0 {
				d.To = []string{d.Answers.From}
			}
		}
		if d.Subject == "" {
			if d.Subject = d.Answers.Subject; !strings.HasPrefix(strings.ToLower(d.Subject), "re:") {
				d.Subject = "Re: " + d.Subject
			}
		}
	}
	var h gomail.Header
	h.SetDate(now)
	h.SetAddressList("From", []*gomail.Address{{Address: from}})
	h.SetSubject(d.Subject)
	if err := h.GenerateMessageID(); err != nil {
		return nil, nil, err
	}
	for _, field := range []struct {
		name string
		list []string
	}{{"To", d.To}, {"Cc", d.Cc}, {"Bcc", d.Bcc}} {
		var people []*gomail.Address
		for _, one := range field.list {
			a, err := mail.ParseAddress(one)
			if err != nil {
				return nil, nil, fmt.Errorf("%q is not an e-mail address", one)
			}
			people = append(people, (*gomail.Address)(a))
			to = append(to, a.Address)
		}
		if len(people) > 0 && field.name != "Bcc" {
			h.SetAddressList(field.name, people)
		}
	}
	if len(to) == 0 {
		return nil, nil, errors.New("say who the mail goes to")
	}
	if d.Answers != nil && d.Answers.MessageID != "" {
		h.SetMsgIDList("In-Reply-To", []string{d.Answers.MessageID})
		h.SetMsgIDList("References", append(d.Answers.refs[:len(d.Answers.refs):len(d.Answers.refs)], d.Answers.MessageID))
	}
	var buf bytes.Buffer
	w, err := gomail.CreateWriter(&buf, h)
	if err != nil {
		return nil, nil, err
	}
	var words gomail.InlineHeader
	words.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	part, err := w.CreateSingleInline(words)
	if err != nil {
		return nil, nil, err
	}
	if _, err := io.WriteString(part, d.Text); err != nil {
		return nil, nil, err
	}
	if err := part.Close(); err != nil {
		return nil, nil, err
	}
	for _, f := range d.Files {
		var ah gomail.AttachmentHeader
		ah.SetFilename(f.Name)
		ah.SetContentType("application/octet-stream", nil)
		p, err := w.CreateAttachment(ah)
		if err != nil {
			return nil, nil, err
		}
		if _, err := p.Write(f.Data); err != nil {
			return nil, nil, err
		}
		if err := p.Close(); err != nil {
			return nil, nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), to, nil
}
