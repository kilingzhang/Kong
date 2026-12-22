package kit

import "kong/locales"

// ImageFailure says why a picture could not be shown.
type ImageFailure uint8

const (
	ImageFailureNone ImageFailure = iota
	// ImageFailureRefused: the computer holding the file does not share it.
	ImageFailureRefused
	ImageFailureMissing
	ImageFailureTooLarge
	// ImageFailureUnreachable: the computer did not answer in time.
	ImageFailureUnreachable
	// ImageFailureUnreadable: the file arrived and is not a picture.
	ImageFailureUnreadable
)

// Text is the line shown under a picture that failed to load.
func (f ImageFailure) Text(tx locales.Messages) string {
	switch f {
	case ImageFailureRefused:
		return tx.ImageLoadRefused()
	case ImageFailureMissing:
		return tx.FilePreviewNotFoundTitle()
	case ImageFailureTooLarge:
		return tx.ImageLoadTooLarge()
	case ImageFailureUnreachable:
		return tx.ImageLoadUnreachable()
	default:
		return tx.ImageLoadUnreadable()
	}
}
