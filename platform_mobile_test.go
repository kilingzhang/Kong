//go:build ios || android

package main

import (
	"testing"

	"github.com/egoist/mygo/plugins/imagepicker"
)

func TestMobilePhotoLibraryPickerAllowsVideos(t *testing.T) {
	opts := mobilePhotoLibraryPickerOptions()
	if opts.Kind != imagepicker.Any {
		t.Fatalf("mobilePhotoLibraryPickerOptions().Kind = %q, want %q", opts.Kind, imagepicker.Any)
	}
	if opts.Limit != -1 {
		t.Fatalf("mobilePhotoLibraryPickerOptions().Limit = %d, want -1", opts.Limit)
	}
}

func TestMobileCameraCaptureAllowsVideos(t *testing.T) {
	opts := mobileCameraCaptureOptions()
	if opts.Kind != imagepicker.Any {
		t.Fatalf("mobileCameraCaptureOptions().Kind = %q, want %q", opts.Kind, imagepicker.Any)
	}
}
