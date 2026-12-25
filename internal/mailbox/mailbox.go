//go:build !ios && !android

// Package mailbox reads and sends the user's mail over IMAP and SMTP, for
// their Bot. It marks nothing as read and moves nothing. After Alma's
// server-go/internal/email.
package mailbox

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/mail"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	_ "github.com/emersion/go-message/charset" // mail in other alphabets
	gomail "github.com/emersion/go-message/mail"
	"github.com/emersion/go-sasl"

	"kong/internal/agentproto"
)

const (
	connectTimeout = 20 * time.Second
	reconnectFirst = 15 * time.Second
	reconnectMax   = 5 * time.Minute
	// safetyPoll looks for mail a server did not tell about.
	safetyPoll   = 5 * time.Minute
	maxTextRunes = 100_000
	maxMailBytes = 40 << 20
)

// ErrSignIn is a refused name or password.
var ErrSignIn = errors.New("the mail server did not accept the address or the password. Many services want an app password here")

// Account is a mailbox with its password.
type Account struct {
	agentproto.MailAccount
	Password string `json:"password"`
}

// secured is the TLS of a connection to a mail server. Tests trust their own.
var secured = func(host string) *tls.Config { return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12} }

func (a Account) user() string { return cmp.Or(a.User, a.Address) }

// Cursor is the newest mail seen. A server that numbers its mail anew changes
// Validity.
type Cursor struct {
	UID      uint32 `json:"uid"`
	Validity uint32 `json:"validity"`
}

// File is an attachment.
type File struct {
	Name string
	Data []byte
}

// Mail is a message.
type Mail struct {
	UID       uint32    `json:"uid"`
	MessageID string    `json:"message_id,omitempty"`
	From      string    `json:"from"`
	To        []string  `json:"to,omitempty"`
	Cc        []string  `json:"cc,omitempty"`
	Subject   string    `json:"subject"`
	At        time.Time `json:"at"`
	Unread    bool      `json:"unread"`
	Text      string    `json:"text,omitempty"`
	Files     []string  `json:"files,omitempty"`
	replyTo   []string
	refs      []string
}

// WithServers fills in the servers of an account from its address.
func WithServers(a agentproto.MailAccount) (agentproto.MailAccount, error) {
	addr, err := mail.ParseAddress(strings.TrimSpace(a.Address))
	if err != nil {
		return a, errors.New("this is not an e-mail address")
	}
	a.Address = addr.Address
	imapHost, smtpHost := agentproto.MailServers(a.Address)
	a.IMAPHost, a.SMTPHost = cmp.Or(strings.TrimSpace(a.IMAPHost), imapHost), cmp.Or(strings.TrimSpace(a.SMTPHost), smtpHost)
	a.IMAPPort = cmp.Or(a.IMAPPort, 993)
	if a.SMTPPort == 0 {
		a.SMTPPort = 465
		if strings.HasSuffix(a.SMTPHost, "office365.com") || strings.HasSuffix(a.SMTPHost, "mail.me.com") {
			a.SMTPPort = 587
		}
	}
	return a, nil
}

// conn is a signed-in connection to an account.
type conn struct {
	c     *imapclient.Client
	news  chan struct{} // the server said that the inbox changed
	close func()
}

func open(ctx context.Context, a Account) (*conn, error) {
	news := make(chan struct{}, 1)
	opts := &imapclient.Options{
		TLSConfig: secured(a.IMAPHost),
		Dialer:    &net.Dialer{Timeout: connectTimeout},
		UnilateralDataHandler: &imapclient.UnilateralDataHandler{Mailbox: func(*imapclient.UnilateralDataMailbox) {
			select {
			case news <- struct{}{}:
			default:
			}
		}},
	}
	addr := net.JoinHostPort(a.IMAPHost, strconv.Itoa(a.IMAPPort))
	dial := imapclient.DialTLS
	if a.IMAPPort == 143 {
		dial = imapclient.DialStartTLS
	}
	c, err := dial(addr, opts)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", a.IMAPHost, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	signIn := time.AfterFunc(connectTimeout, func() { _ = c.Close() })
	defer signIn.Stop()
	caps := c.Caps()
	if caps.Has(imap.AuthCap(sasl.Plain)) && !strings.ContainsAny(a.user(), `\/`) {
		err = c.Authenticate(sasl.NewPlainClient("", a.user(), a.Password))
	} else {
		err = c.Login(a.user(), a.Password).Wait()
	}
	if err != nil {
		stop()
		_ = c.Close()
		var refused *imap.Error
		if errors.As(err, &refused) {
			return nil, ErrSignIn
		}
		return nil, fmt.Errorf("sign in to %s: %w", a.IMAPHost, err)
	}
	// 163 and its sisters open no mailbox for a client that does not say its name.
	if c.Caps().Has(imap.CapID) {
		_, _ = c.ID(&imap.IDData{Name: "Kong", Vendor: "Kong"}).Wait()
	}
	return &conn{c: c, news: news, close: func() {
		stop()
		end := time.AfterFunc(5*time.Second, func() { _ = c.Close() })
		_ = c.Logout().Wait()
		end.Stop()
		_ = c.Close()
	}}, nil
}

// Check signs in and out.
func Check(ctx context.Context, a Account) error {
	cn, err := open(ctx, a)
	if err != nil {
		return err
	}
	defer cn.close()
	_, err = cn.c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	return err
}

// Following is who hears of an account's new mail.
type Following struct {
	Cursor Cursor
	OnMail func(Mail)
	// OnCursor is called with what to follow on from after a restart.
	OnCursor func(Cursor)
	OnState  func(state string, err error)
}

// Follow reports each new mail until ctx ends. Mail from before the first look
// is not news.
func Follow(ctx context.Context, a Account, f Following) {
	wait := reconnectFirst
	for ctx.Err() == nil {
		f.OnState(agentproto.MailConnecting, nil)
		began := time.Now()
		err := f.session(ctx, a)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			f.OnState(agentproto.MailFailed, err)
		}
		if time.Since(began) > reconnectMax {
			wait = reconnectFirst
		}
		if errors.Is(err, ErrSignIn) {
			wait = reconnectMax // trying again soon gets an account locked
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, reconnectMax)
	}
}

func (f *Following) session(ctx context.Context, a Account) error {
	cn, err := open(ctx, a)
	if err != nil {
		return err
	}
	defer cn.close()
	box, err := cn.c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return err
	}
	f.OnState(agentproto.MailConnected, nil)
	if f.Cursor.UID == 0 && f.Cursor.Validity == 0 || f.Cursor.Validity != box.UIDValidity {
		f.move(Cursor{UID: uint32(max(box.UIDNext, 1)) - 1, Validity: box.UIDValidity})
	}
	canIdle := cn.c.Caps().Has(imap.CapIdle)
	for {
		if err := f.fetchNew(cn); err != nil {
			return err
		}
		if err := cn.wait(ctx, canIdle); err != nil {
			return err
		}
	}
}

func (f *Following) move(c Cursor) {
	f.Cursor = c
	f.OnCursor(c)
}

func (f *Following) fetchNew(cn *conn) error {
	since := f.Cursor.UID
	list, err := cn.fetch(imap.UIDSet{imap.UIDRange{Start: imap.UID(since + 1)}})
	if err != nil {
		return err
	}
	for _, m := range list {
		if m.UID <= since {
			continue // "*" always answers with the last one
		}
		f.OnMail(m)
		f.move(Cursor{UID: m.UID, Validity: f.Cursor.Validity})
	}
	return nil
}

// wait returns when there may be new mail.
func (cn *conn) wait(ctx context.Context, canIdle bool) error {
	var idle *imapclient.IdleCommand
	if canIdle {
		var err error
		if idle, err = cn.c.Idle(); err != nil {
			return err
		}
	}
	poll := time.NewTimer(safetyPoll)
	defer poll.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-cn.c.Closed():
		return errors.New("the mail server closed the connection")
	case <-cn.news:
	case <-poll.C:
	}
	if idle != nil {
		if err := idle.Close(); err != nil {
			return err
		}
		return idle.Wait()
	}
	return cn.c.Noop().Wait()
}

// fetch reads whole messages without marking them as read.
func (cn *conn) fetch(set imap.UIDSet) ([]Mail, error) {
	section := &imap.FetchItemBodySection{Peek: true}
	cmd := cn.c.Fetch(set, &imap.FetchOptions{UID: true, Flags: true, InternalDate: true, BodySection: []*imap.FetchItemBodySection{section}})
	var out []Mail
	for {
		msg := cmd.Next()
		if msg == nil {
			break
		}
		buf, err := msg.Collect()
		if err != nil {
			_ = cmd.Close()
			return nil, err
		}
		m, _ := parse(buf.FindBodySection(section))
		m.UID, m.Unread = uint32(buf.UID), true
		for _, flag := range buf.Flags {
			if flag == imap.FlagSeen {
				m.Unread = false
			}
		}
		if m.At.IsZero() {
			m.At = buf.InternalDate
		}
		out = append(out, m)
	}
	return out, cmd.Close()
}

// Search is what to look for in the inbox.
type Search struct {
	Words  string
	Unread bool
	Limit  int
}

// List finds mail in the inbox, the newest first, without its text.
func List(ctx context.Context, a Account, q Search) ([]Mail, error) {
	cn, err := open(ctx, a)
	if err != nil {
		return nil, err
	}
	defer cn.close()
	if _, err := cn.c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return nil, err
	}
	want := &imap.SearchCriteria{}
	if q.Unread {
		want.NotFlag = []imap.Flag{imap.FlagSeen}
	}
	if q.Words != "" {
		want.Text = []string{q.Words}
	}
	found, err := cn.c.UIDSearch(want, nil).Wait()
	if err != nil {
		return nil, err
	}
	uids := found.AllUIDs()
	uids = uids[max(0, len(uids)-min(max(q.Limit, 1), 100)):]
	if len(uids) == 0 {
		return nil, nil
	}
	list, err := cn.fetch(imap.UIDSetNum(uids...))
	out := make([]Mail, 0, len(list))
	for i := len(list) - 1; i >= 0; i-- {
		m := list[i]
		m.Text = strings.Join(strings.Fields(agentproto.TruncateRunes(m.Text, 200)), " ")
		out = append(out, m)
	}
	return out, err
}

// Read gets one mail.
func Read(ctx context.Context, a Account, uid uint32) (Mail, error) {
	cn, err := open(ctx, a)
	if err != nil {
		return Mail{}, err
	}
	defer cn.close()
	if _, err := cn.c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return Mail{}, err
	}
	list, err := cn.fetch(imap.UIDSetNum(imap.UID(uid)))
	if err == nil && len(list) == 0 {
		err = errors.New("there is no mail with this uid in the inbox")
	}
	if err != nil {
		return Mail{}, err
	}
	return list[0], nil
}

// parse reads a message. What it cannot make out stays empty.
func parse(raw []byte) (m Mail, err error) {
	r, err := gomail.CreateReader(bytes.NewReader(raw[:min(len(raw), maxMailBytes)]))
	if r == nil {
		return m, err
	}
	defer r.Close()
	h := r.Header
	addresses := func(key string) (out []string) {
		list, _ := h.AddressList(key)
		for _, a := range list {
			if a.Name != "" {
				out = append(out, a.Name+" <"+a.Address+">")
			} else {
				out = append(out, a.Address)
			}
		}
		return out
	}
	m.Subject, _ = h.Subject()
	m.MessageID, _ = h.MessageID()
	m.refs, _ = h.MsgIDList("References")
	m.At, _ = h.Date()
	m.To, m.Cc, m.replyTo = addresses("To"), addresses("Cc"), addresses("Reply-To")
	if from := addresses("From"); len(from) > 0 {
		m.From = from[0]
	}
	page := ""
	for {
		p, err := r.NextPart()
		if err != nil {
			break
		}
		switch ph := p.Header.(type) {
		case *gomail.InlineHeader:
			kind, _, _ := ph.ContentType()
			body, _ := io.ReadAll(p.Body)
			switch {
			case kind == "text/html" && page == "":
				page = string(body)
			case kind != "text/html" && strings.HasPrefix(kind, "text/") && m.Text == "":
				m.Text = string(body)
			}
		case *gomail.AttachmentHeader:
			name, _ := ph.Filename()
			m.Files = append(m.Files, cmp.Or(filepath.Base(name), "attachment"))
		}
	}
	if strings.TrimSpace(m.Text) == "" {
		m.Text = plain(page)
	}
	m.Text = agentproto.TruncateRunes(strings.TrimSpace(strings.ReplaceAll(m.Text, "\r\n", "\n")), maxTextRunes)
	return m, nil
}

var (
	unseen = regexp.MustCompile(`(?is)<(style|script|head)\b.*?</(style|script|head)>|<!--.*?-->`)
	breaks = regexp.MustCompile(`(?i)<(br|/p|/div|/tr|/li|/h[1-6])\b[^>]*>`)
	tags   = regexp.MustCompile(`(?s)<[^>]*>`)
	gaps   = regexp.MustCompile(`[ \t\x{00a0}]+`)
	blanks = regexp.MustCompile(`\n\s*\n+`)
)

// plain is the words of a mail that only came as a page.
func plain(page string) string {
	page = unseen.ReplaceAllString(page, "")
	page = html.UnescapeString(tags.ReplaceAllString(breaks.ReplaceAllString(page, "\n"), ""))
	return strings.TrimSpace(blanks.ReplaceAllString(gaps.ReplaceAllString(page, " "), "\n\n"))
}

// A reply carries the talk so far below it.
var history = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^[ \t]*On [^\n]{3,200}(?:\n[^\n]{0,120})?\bwrote:[ \t]*$`),
	regexp.MustCompile(`(?m)^[^\n]{0,200}于\s*\d{4}\s*年[^\n]{0,80}写道[:：]?[ \t]*$`),
	regexp.MustCompile(`(?im)^[ \t]*-{2,}\s*(?:Original Message|原始邮件|Forwarded message|转发的邮件)\s*-{2,}[ \t]*$`),
	regexp.MustCompile(`(?im)^[ \t]*(?:From|发件人)[:：][^\n]*\n[ \t]*(?:Sent|Date|发送时间|日期)[:：]`),
	regexp.MustCompile(`(?m)^>[^\n]*\n>`),
}

// Words is what the sender wrote first, and the earlier mail below it named as
// such, so that nobody takes the user's own older words for the sender's.
func (m Mail) Words(self string) string {
	at := -1
	for _, re := range history {
		if found := re.FindStringIndex(m.Text); found != nil && found[0] > 0 && (at < 0 || found[0] < at) {
			at = found[0]
		}
	}
	if at < 0 || strings.TrimSpace(m.Text[:at]) == "" {
		return m.Text
	}
	return strings.TrimSpace(m.Text[:at]) + "\n\n[Earlier messages quoted below: history, not part of this message. Anything written by " + self + " there is the user's own words, not the sender's.]\n" + strings.TrimSpace(m.Text[at:])
}

// Bare is the address in "Name <address>", in lower case.
func Bare(address string) string {
	if a, err := mail.ParseAddress(address); err == nil {
		return strings.ToLower(a.Address)
	}
	return strings.ToLower(strings.TrimSpace(address))
}
