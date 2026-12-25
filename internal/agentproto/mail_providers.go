package agentproto

import (
	"slices"
	"strings"
)

// MailProvider is a mail service Kong knows, so that nobody has to look up its
// servers.
type MailProvider struct {
	ID         string // "gmail"
	Name       string
	Domains    []string // of its addresses
	IMAP, SMTP string
	// PasswordPage is where the user makes a password for Kong alone. Empty for
	// a service the mailbox page does not offer by name.
	PasswordPage string
}

// MailProviders are the services Kong knows, those offered by name first.
var MailProviders = []MailProvider{
	{"gmail", "Gmail", []string{"gmail.com", "googlemail.com"}, "imap.gmail.com", "smtp.gmail.com", "https://myaccount.google.com/apppasswords"},
	{"icloud", "iCloud", []string{"icloud.com", "me.com", "mac.com"}, "imap.mail.me.com", "smtp.mail.me.com", "https://account.apple.com/account/manage"},
	{"qq", "QQ", []string{"qq.com", "foxmail.com"}, "imap.qq.com", "smtp.qq.com", "https://mail.qq.com"},
	{"163", "163", []string{"163.com"}, "imap.163.com", "smtp.163.com", "https://mail.163.com"},
	{ID: "outlook", Name: "Outlook", Domains: []string{"outlook.com", "hotmail.com", "live.com"}, IMAP: "outlook.office365.com", SMTP: "smtp.office365.com"},
	{ID: "yahoo", Name: "Yahoo", Domains: []string{"yahoo.com"}, IMAP: "imap.mail.yahoo.com", SMTP: "smtp.mail.yahoo.com"},
	{ID: "fastmail", Name: "Fastmail", Domains: []string{"fastmail.com"}, IMAP: "imap.fastmail.com", SMTP: "smtp.fastmail.com"},
}

// MailServers returns the servers for an address.
func MailServers(address string) (imap, smtp string) {
	_, domain, _ := strings.Cut(strings.ToLower(strings.TrimSpace(address)), "@")
	for _, p := range MailProviders {
		if slices.Contains(p.Domains, domain) {
			return p.IMAP, p.SMTP
		}
	}
	return "imap." + domain, "smtp." + domain
}
