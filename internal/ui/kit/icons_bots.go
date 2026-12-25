package kit

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
)

func botIcon(symbol, body string) IconRef {
	return IconRef{
		Symbol: symbol, Weight: sfsymbols.Regular,
		SVG: ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.35" stroke-linecap="round" stroke-linejoin="round">` + body + `</svg>`)),
	}
}

// The icons of the small lines in a chat with a bot, which say what it did.
var (
	ClockIcon    = botIcon("clock", `<circle cx="8" cy="8" r="5.75"/><path d="M8 4.9V8l2.1 1.4"/>`)
	MailIcon     = botIcon("envelope", `<rect x="1.9" y="3.4" width="12.2" height="9.2" rx="1.6"/><path d="M2.3 4.6 8 8.9l5.7-4.3"/>`)
	CalendarIcon = botIcon("calendar", `<rect x="2.3" y="3" width="11.4" height="10.6" rx="1.7"/><path d="M2.3 6.4h11.4M5.3 1.8v2.4M10.7 1.8v2.4"/>`)
	MessageIcon  = botIcon("bubble.left", `<path d="M2.2 4.6a1.8 1.8 0 0 1 1.8-1.8h8a1.8 1.8 0 0 1 1.8 1.8v4.6A1.8 1.8 0 0 1 12 11H7l-2.9 2.4V11H4a1.8 1.8 0 0 1-1.8-1.8z"/>`)
	BrainIcon    = botIcon("brain", `<path d="M8 3.200v9.600M8 4a2 2 0 0 0-3.800.6A2.200 2.200 0 0 0 3 8.200a2.300 2.300 0 0 0 1.700 3.400A1.900 1.900 0 0 0 8 12M8 4a2 2 0 0 1 3.800.6A2.200 2.200 0 0 1 13 8.200a2.300 2.300 0 0 1-1.700 3.400A1.900 1.900 0 0 1 8 12"/>`)
	HeartIcon    = botIcon("heart", `<path d="M8 13.300S2.300 10.100 2.300 6.200a3 3 0 0 1 5.700-1.300 3 3 0 0 1 5.700 1.300C13.700 10.100 8 13.300 8 13.300z"/>`)
	JournalIcon  = botIcon("book.closed", `<path d="M4.600 2.200h7.200a1.200 1.200 0 0 1 1.200 1.200v10.400H4.600A1.600 1.600 0 0 1 3 12.200V3.800a1.600 1.600 0 0 1 1.600-1.600zM3 12.200a1.600 1.600 0 0 1 1.600-1.600H13M6.200 5.400h4"/>`)
	SproutIcon   = botIcon("leaf", `<path d="M8 13.800V8.400M8 8.400C8 5.900 6.200 4.200 2.700 4.200 2.700 7 4.700 8.400 8 8.400zM8 7.200c0-2.600 1.900-4.500 5.300-4.500 0 3-1.900 4.500-5.300 4.500z"/>`)
	ScreenIcon   = WSRemoteDesktopIcon
	ReactIcon    = botIcon("face.smiling", `<circle cx="8" cy="8" r="5.75"/><path d="M5.500 9.400a2.900 2.900 0 0 0 5 0M6.100 6.400v.2M9.900 6.400v.2"/>`)
)

// PersonIcon stands for the user where their account has no picture.
var PersonIcon = botIcon("person.fill", `<g fill="currentColor" stroke="none"><circle cx="8" cy="5.3" r="3"/><path d="M2.4 13.4c0-2.700 2.500-4.300 5.600-4.300s5.600 1.600 5.600 4.300c0 .5-.4.8-.9.8H3.300c-.5 0-.9-.3-.9-.8z"/></g>`)
