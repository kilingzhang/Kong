package portfwd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestBrowseReasonOf(t *testing.T) {
	dial := func(err error) error { return &net.OpError{Op: "dial", Net: "tcp", Err: err} }
	for name, tc := range map[string]struct {
		err  error
		want BrowseReason
	}{
		"nil":             {nil, ""},
		"known":           {fmt.Errorf("dial: %w", &BrowseError{Reason: BrowseProxy, Err: errors.New("x")}), BrowseProxy},
		"policy":          {dial(fmt.Errorf("%w: metadata", ErrPolicyDenied)), BrowseBlocked},
		"no such name":    {dial(&net.DNSError{IsNotFound: true}), BrowseNotFound},
		"slow DNS":        {dial(&net.DNSError{IsTimeout: true}), BrowseTimeout},
		"timeout":         {dial(os.ErrDeadlineExceeded), BrowseTimeout},
		"context":         {context.DeadlineExceeded, BrowseTimeout},
		"refused":         {dial(os.NewSyscallError("connect", syscall.ECONNREFUSED)), BrowseRefused},
		"refused Windows": {dial(os.NewSyscallError("connectex", syscall.Errno(10061))), BrowseRefused},
		"other":           {dial(os.NewSyscallError("connect", syscall.EHOSTUNREACH)), BrowseFailed},
	} {
		if got := BrowseReasonOf(tc.err); got != tc.want {
			t.Errorf("%s = %q, want %q", name, got, tc.want)
		}
	}
}

func TestClientUpgradeKeepsTheReason(t *testing.T) {
	for _, reason := range []BrowseReason{"", BrowseRefused} {
		client, server := net.Pipe()
		go func() {
			defer server.Close()
			_, _ = http.ReadRequest(bufio.NewReader(server))
			header := ""
			if reason != "" {
				header = BrowseReasonHeader + ": " + string(reason) + "\r\n"
			}
			_, _ = io.WriteString(server, "HTTP/1.1 502 Bad Gateway\r\n"+header+"Content-Length: 4\r\n\r\nboom")
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := ClientUpgrade(ctx, client, BrowsePath, "", nil, nil)
		cancel()
		want := reason
		if want == "" {
			want = BrowseFailed // a computer that gives no reason
		}
		if err == nil || err.Error() != "portfwd: tunnel handshake HTTP 502: boom" || BrowseReasonOf(err) != want {
			t.Fatalf("%q: %v (%q)", reason, err, BrowseReasonOf(err))
		}
	}
}
