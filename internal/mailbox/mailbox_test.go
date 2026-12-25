//go:build !ios && !android

package mailbox

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"kong/internal/agentproto"
)

// serverTLS is a certificate for this test alone, which the mailbox trusts.
func serverTLS(t *testing.T) *tls.Config {
	t.Helper()
	web := httptest.NewUnstartedServer(nil)
	web.StartTLS()
	t.Cleanup(web.Close)
	roots := x509.NewCertPool()
	roots.AddCert(web.Certificate())
	before := secured
	secured = func(string) *tls.Config {
		return &tls.Config{RootCAs: roots, ServerName: "example.com"}
	}
	t.Cleanup(func() { secured = before })
	return &tls.Config{Certificates: web.TLS.Certificates}
}

func port(t *testing.T, l net.Listener) int {
	t.Helper()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	n, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// inbox is a mail server with one mailbox.
func inbox(t *testing.T) (Account, func(raw string)) {
	t.Helper()
	conf := serverTLS(t)
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("me@example.com", "app-password")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps: imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIdle: {}},
	})
	l, err := tls.Listen("tcp", "127.0.0.1:0", conf)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	put := func(raw string) {
		t.Helper()
		if _, err := user.Append("INBOX", strings.NewReader(strings.ReplaceAll(raw, "\n", "\r\n")), &imap.AppendOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	return Account{MailAccount: agentproto.MailAccount{ID: "a", Address: "me@example.com", IMAPHost: "127.0.0.1", IMAPPort: port(t, l)}, Password: "app-password"}, put
}

const dinner = `From: Amy <amy@example.com>
To: me@example.com
Subject: =?utf-8?b?UmU6IERpbm5lcj8=?=
Message-ID: <d1@example.com>
References: <d0@example.com>
Date: Thu, 24 Dec 2026 10:00:00 +0000
Content-Type: text/plain; charset=utf-8

7pm works for me.

On Wed, Dec 23, 2026 at 9:00 AM Me <me@example.com> wrote:
> Shall we say 7?
`

func TestFollowReportsOnlyNewMail(t *testing.T) {
	acct, put := inbox(t)
	put("From: old@example.com\nSubject: Old\n\nOld news.\n")
	ctx, cancel := context.WithCancel(context.Background())
	mails, states, cursors := make(chan Mail, 9), make(chan string, 9), make(chan Cursor, 9)
	done := make(chan struct{})
	go func() {
		defer close(done)
		Follow(ctx, acct, Following{
			OnMail: func(m Mail) { mails <- m }, OnCursor: func(c Cursor) { cursors <- c },
			OnState: func(s string, err error) { states <- s },
		})
	}()
	if a, b := <-states, <-states; a != agentproto.MailConnecting || b != agentproto.MailConnected {
		t.Fatalf("states %s, %s", a, b)
	}
	first := <-cursors
	put(dinner)
	var got Mail
	select {
	case got = <-mails:
	case <-time.After(10 * time.Second):
		t.Fatal("the new mail was not reported")
	}
	if got.From != "Amy <amy@example.com>" || got.Subject != "Re: Dinner?" || !got.Unread || first.UID+1 != got.UID {
		t.Fatalf("got %+v after %+v", got, first)
	}
	words := got.Words("me@example.com")
	if fresh, old, ok := strings.Cut(words, "[Earlier messages"); !ok || strings.TrimSpace(fresh) != "7pm works for me." || !strings.Contains(old, "Shall we say 7?") {
		t.Fatalf("its words:\n%s", words)
	}
	if c := <-cursors; c.UID != got.UID {
		t.Fatalf("the cursor is at %d", c.UID)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("following did not end")
	}
}

func TestListReadAndSignIn(t *testing.T) {
	acct, put := inbox(t)
	put(dinner)
	put("From: shop@example.com\nSubject: Sale\nMIME-Version: 1.0\nContent-Type: multipart/mixed; boundary=b\n\n--b\nContent-Type: text/html\n\n<style>p{}</style><p>Half&nbsp;price</p><p>today</p>\n--b\nContent-Type: application/pdf\nContent-Disposition: attachment; filename=\"../offer.pdf\"\n\nx\n--b--\n")
	ctx := context.Background()
	list, err := List(ctx, acct, Search{Limit: 20})
	if err != nil || len(list) != 2 || list[0].Subject != "Sale" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if list, err = List(ctx, acct, Search{Words: "7pm", Limit: 20}); err != nil || len(list) != 1 || list[0].Subject != "Re: Dinner?" {
		t.Fatalf("search = %+v, %v", list, err)
	}
	sale, err := Read(ctx, acct, 2)
	if err != nil || sale.Text != "Half price\ntoday" || len(sale.Files) != 1 || sale.Files[0] != "offer.pdf" {
		t.Fatalf("read = %+v, %v", sale, err)
	}
	if list, _ := List(ctx, acct, Search{Unread: true, Limit: 20}); len(list) != 2 {
		t.Fatalf("reading marked mail as read: %+v", list)
	}
	acct.Password = "wrong"
	if err := Check(ctx, acct); !errors.Is(err, ErrSignIn) {
		t.Fatalf("a wrong password: %v", err)
	}
}

// postOffice takes one mail over SMTP.
func postOffice(t *testing.T) (int, <-chan string) {
	t.Helper()
	conf := serverTLS(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	got := make(chan string, 1)
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		said, r := &strings.Builder{}, bufio.NewReader(c)
		say := func(line string) { _, _ = c.Write([]byte(line + "\r\n")) }
		say("220 ready")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			said.WriteString(line)
			switch word := strings.ToUpper(strings.Fields(line + " x")[0]); word {
			case "EHLO":
				say("250-hello")
				say("250-STARTTLS")
				say("250 AUTH PLAIN")
			case "STARTTLS":
				say("220 go on")
				c = tls.Server(c, conf)
				r = bufio.NewReader(c)
			case "AUTH":
				say("235 welcome")
			case "DATA":
				say("354 go on")
				for line != ".\r\n" {
					if line, err = r.ReadString('\n'); err != nil {
						return
					}
					said.WriteString(line)
				}
				say("250 taken")
				got <- said.String()
			default:
				say("250 ok")
			}
		}
	}()
	return port(t, l), got
}

func TestSendAnswersAMail(t *testing.T) {
	at, got := postOffice(t)
	acct := Account{MailAccount: agentproto.MailAccount{Address: "me@example.com", SMTPHost: "127.0.0.1", SMTPPort: at}, Password: "app-password"}
	answered, err := parse([]byte(strings.ReplaceAll(dinner, "\n", "\r\n")))
	if err != nil {
		t.Fatal(err)
	}
	if err := Send(context.Background(), acct, Draft{Bcc: []string{"Zoe <zoe@example.com>"}, Text: "See you there", Files: []File{{"map.txt", []byte("left")}}, Answers: &answered}); err != nil {
		t.Fatal(err)
	}
	said := <-got
	for _, want := range []string{"RCPT TO:<amy@example.com>", "RCPT TO:<zoe@example.com>", "Subject: Re: Dinner?", "In-Reply-To: <d1@example.com>", "References: <d0@example.com> <d1@example.com>", "See you there", "map.txt"} {
		if !strings.Contains(said, want) {
			t.Errorf("no %q in:\n%s", want, said)
		}
	}
	if _, data, _ := strings.Cut(said, "DATA"); strings.Contains(data, "zoe@") {
		t.Error("everyone can read who got it in secret")
	}
	if err := Send(context.Background(), acct, Draft{Text: "to nobody"}); err == nil {
		t.Error("a mail to nobody went out")
	}
}

func TestWithServers(t *testing.T) {
	for address, want := range map[string]string{"a@gmail.com": "imap.gmail.com smtp.gmail.com 465", "A <a@icloud.com>": "imap.mail.me.com smtp.mail.me.com 587", "a@163.com": "imap.163.com smtp.163.com 465", "a@foxmail.com": "imap.qq.com smtp.qq.com 465", "a@firm.example": "imap.firm.example smtp.firm.example 465"} {
		a, err := WithServers(agentproto.MailAccount{Address: address})
		if got := a.IMAPHost + " " + a.SMTPHost + " " + strconv.Itoa(a.SMTPPort); err != nil || got != want {
			t.Errorf("%s: %s, %v", address, got, err)
		}
	}
	if _, err := WithServers(agentproto.MailAccount{Address: "nobody"}); err == nil {
		t.Error("nobody is an address")
	}
}

// 163 opens no mailbox before the client said its name.
func TestSaysItsName(t *testing.T) {
	l, err := tls.Listen("tcp", "127.0.0.1:0", serverTLS(t))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	go func() {
		c, err := l.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		named := false
		fmt.Fprint(c, "* OK [CAPABILITY IMAP4rev1 ID] ready\r\n")
		for in := bufio.NewScanner(c); in.Scan(); {
			tag, rest, _ := strings.Cut(in.Text(), " ")
			word, _, _ := strings.Cut(rest, " ")
			switch strings.ToUpper(word) {
			case "CAPABILITY":
				fmt.Fprint(c, "* CAPABILITY IMAP4rev1 ID\r\n")
			case "ID":
				named = strings.Contains(rest, "Kong")
				fmt.Fprint(c, "* ID NIL\r\n")
			case "SELECT", "EXAMINE":
				if !named {
					fmt.Fprintf(c, "%s NO Unsafe Login\r\n", tag)
					continue
				}
				fmt.Fprint(c, "* 0 EXISTS\r\n")
			}
			fmt.Fprintf(c, "%s OK done\r\n", tag)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := Check(ctx, Account{MailAccount: agentproto.MailAccount{Address: "me@163.com", IMAPHost: "127.0.0.1", IMAPPort: port(t, l)}, Password: "code"}); err != nil {
		t.Fatal(err)
	}
}
