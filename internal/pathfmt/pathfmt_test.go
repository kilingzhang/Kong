package pathfmt

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDisplayDeviceLabelHidesMachineIDs(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"host id", "hostid:a6b03a0572d6f465", ""},
		{"icloud host id", "icloud:hostid:a6b03a0572d6f465", ""},
		{"peer host id", "kongd-peer:hostid:a6b03a0572d6f465", ""},
		{"host entity id", "host:peer-a", ""},
		{"icloud entity id", "icloud:studio", ""},
		{"paired entity id", "paired:studio", ""},
		{"generic client", "Kong Mobile", ""},
		{"generic cli", "kong-cli", ""},
		{"prefixed host id", "kong-hostid:a6b03a0572d6f465", ""},
		{"prefixed local placeholder", "kong-localhost", ""},
		{"prefixed generic placeholder", "kong-kong", ""},
		{"local placeholder", "local", ""},
		{"display prefix", "kong-Studio Mac", "Studio Mac"},
		{"real name", "Mac Studio", "Mac Studio"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DisplayDeviceLabel(tc.in); got != tc.want {
				t.Fatalf("DisplayDeviceLabel(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestDisplayHostLabelStripsEveryKongPrefix(t *testing.T) {
	cases := map[string]string{
		"Kong-dev":          "dev",
		"KONG-dev":          "dev",
		"Kong-Kong-dev":     "dev",
		"  kong-KONG-dev  ": "dev",
		"Kong-Studio-Mac":   "Studio-Mac",
		"device-kong-proxy": "device-kong-proxy",
		"kong-":             "kong-",
		"Kong":              "Kong",
		"":                  "",
	}
	for in, want := range cases {
		if got := DisplayHostLabel(in); got != want {
			t.Fatalf("DisplayHostLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstDisplayHostLabelStripsPrefixAndSkipsGeneric(t *testing.T) {
	if got := FirstDisplayHostLabel("Kong-Kong-dev-remote", "other-host"); got != "dev-remote" {
		t.Fatalf("FirstDisplayHostLabel = %q, want dev-remote", got)
	}
	if got := FirstDisplayHostLabel("Kong", "hostid:abc", "studio-pc"); got != "studio-pc" {
		t.Fatalf("FirstDisplayHostLabel generic fallback = %q, want studio-pc", got)
	}
	if got := FirstDisplayHostLabel("Kong", ""); got != "" {
		t.Fatalf("FirstDisplayHostLabel empty = %q, want empty", got)
	}
}

func TestShortenHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	home = filepath.Clean(home)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"home itself", home, "~"},
		{"project inside home", filepath.Join(home, "Kong"), "~/Kong"},
		{
			"state dir socket",
			filepath.Join(home, "Library", "Application Support", "Kong", "server.sock"),
			"~/Library/Application Support/Kong/server.sock",
		},
		{"trailing separator", home + string(filepath.Separator), "~/"},
		{"outside home", "/opt/homebrew/bin/codex", "/opt/homebrew/bin/codex"},
		{"sibling sharing prefix", home + "-other/data", home + "-other/data"},
		{"relative path", "internal/main.go", "internal/main.go"},
		{"already abbreviated", "~/Kong", "~/Kong"},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShortenHome(tc.in); got != tc.want {
				t.Fatalf("ShortenHome(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestShortenHomeInText(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	home = filepath.Clean(home)
	socket := filepath.Join(home, "Library", "Application Support", "Kong", "server.sock")

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			"embedded absolute path",
			"open " + socket + ": no such file",
			"open ~/Library/Application Support/Kong/server.sock: no such file",
		},
		{
			"bare home in prose",
			"workspace root is " + home + ".",
			"workspace root is ~.",
		},
		{
			"outside home untouched",
			"open /opt/homebrew/bin/codex: denied",
			"open /opt/homebrew/bin/codex: denied",
		},
		{
			"sibling sharing prefix untouched",
			filepath.Join(home+"-other", "data"),
			filepath.Join(home+"-other", "data"),
		},
		{"sibling file sharing prefix untouched", home + ".txt", home + ".txt"},
		{"sibling with port untouched", home + ":8080", home + ":8080"},
		{"no paths", "build finished in 3s", "build finished in 3s"},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ShortenHomeInText(tc.in); got != tc.want {
				t.Fatalf("ShortenHomeInText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTitleShowsCwd(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("home directory unavailable")
	}
	home = filepath.Clean(home)

	cases := []struct {
		name  string
		title string
		cwd   string
		want  bool
	}{
		{"prompt title with home", "dev@host:~/sample-corner-store", filepath.Join(home, "sample-corner-store"), true},
		{"prompt title with nested path", "dev@host:~/work/demo", filepath.Join(home, "work", "demo"), true},
		{"absolute prompt title", "dev@host:/srv/app", "/srv/app", true},
		{"prompt title with trailing slash", "dev@host:/srv/app/", "/srv/app", true},
		{"windows ssh prompt title", `dev@win:F:\Game\g0`, `F:\Game\g0`, true},
		{"windows powershell prompt title", `PS F:\Game\g0\`, `f:\game\g0`, true},
		{"windows different dir", `dev@win:F:\Game\other`, `F:\Game\g0`, false},
		{"home prompt title", "dev@host:~", home, true},
		{"home prompt title outside home", "dev@host:~", "/opt/app", false},
		{"command title", "npm run dev", filepath.Join(home, "sample-corner-store"), false},
		{"bare directory title", "sample-corner-store", filepath.Join(home, "sample-corner-store"), false},
		{"different directory", "dev@host:~/other", filepath.Join(home, "sample-corner-store"), false},
		{"empty title", "", home, false},
		{"empty cwd", "dev@host:~/sample-corner-store", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TitleShowsCwd(tc.title, tc.cwd); got != tc.want {
				t.Fatalf("TitleShowsCwd(%q, %q) = %v, want %v", tc.title, tc.cwd, got, tc.want)
			}
		})
	}
}

func TestIsClientLocalAttachmentPath(t *testing.T) {
	stateDir := filepath.Join(filepath.VolumeName(os.TempDir()), string(filepath.Separator), "mock", "kong-state")
	voiceFile := filepath.Join(stateDir, "voice", "note.wav")
	tmpFile := filepath.Join(os.TempDir(), "kong-pasted-shot.png")

	cases := []struct {
		name string
		path string
		want bool
	}{
		{"empty", "", false},
		{"whitespace", "   ", false},
		{"ios container", "/private/var/mobile/Containers/Data/Application/123/tmp/shot.png", true},
		{"state dir child", voiceFile, true},
		{"temp dir child", tmpFile, true},
		{"remote repo file", "/Users/dev/Kong/README.md", false},
		{"state dir sibling prefix", stateDir + "-other/file.txt", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsClientLocalAttachmentPath(stateDir, tc.path); got != tc.want {
				t.Fatalf("IsClientLocalAttachmentPath(%q, %q) = %v, want %v", stateDir, tc.path, got, tc.want)
			}
		})
	}
}
