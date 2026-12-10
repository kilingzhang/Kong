//go:build darwin && !ios

package hostsys

import "testing"

func TestNormalizeFileExtension(t *testing.T) {
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "md", want: "md"},
		{in: ".MD ", want: "md"},
		{in: "*.xxxx", want: "xxxx"},
		{in: "", wantErr: true},
		{in: ".", wantErr: true},
		{in: "a/b", wantErr: true},
		{in: "a b", wantErr: true},
	}
	for _, tc := range cases {
		got, err := NormalizeFileExtension(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("NormalizeFileExtension(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeFileExtension(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
}

func TestInspectFileExtensionDefault(t *testing.T) {
	info, err := InspectFileExtensionDefault(".json")
	if err != nil {
		t.Fatalf("InspectFileExtensionDefault(.json): %v", err)
	}
	if info.Extension != "json" {
		t.Fatalf("Extension = %q, want json", info.Extension)
	}
	if info.UTI != "public.json" {
		t.Fatalf("UTI = %q, want public.json", info.UTI)
	}

	dyn, err := InspectFileExtensionDefault(".xxxx")
	if err != nil {
		t.Fatalf("InspectFileExtensionDefault(.xxxx): %v", err)
	}
	if dyn.UTI == "" {
		t.Fatalf("expected non-empty dynamic UTI for .xxxx")
	}
}
