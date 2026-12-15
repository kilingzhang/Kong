// Package signinsheet shows an app's sign-in page over Kong on iPhone and
// iPad. Kong stays in front behind it, so the listener the page comes back to
// keeps running, which it would not with the page in Safari.
package signinsheet

import "context"

// Service shows a page in the system's sign-in sheet.
//
//mygo:native
type Service interface {
	// Show returns when the user closes the sheet. Ending ctx closes it.
	Show(ctx context.Context, url string) error
}
