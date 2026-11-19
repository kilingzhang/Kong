//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

func (s *Service) diagOperationFailure(event, stage string, sess Session, err error) {
	if s.diag == nil || errors.Is(err, context.Canceled) {
		return
	}
	fields := map[string]any{"stage": stage}
	if sess.ID != "" {
		fields["session_id"] = sess.ID
	}
	if sess.Lineage.ParentSessionID != "" {
		fields["parent_session_id"] = sess.Lineage.ParentSessionID
	}
	if tid := sess.ActiveNativeThreadID(); tid != "" {
		fields["thread_id"] = tid
	}
	var rpcErr *protocol.RPCError
	switch {
	case errors.As(err, &rpcErr):
		fields["upstream_rpc_code"] = rpcErr.Code()
	case errors.Is(err, context.DeadlineExceeded):
		fields["reason"] = "timeout"
	case errors.Is(err, syscall.EMFILE), errors.Is(err, syscall.ENFILE):
		fields["reason"] = "file_descriptor_limit"
	case errors.Is(err, os.ErrNotExist), errors.Is(err, ErrSessionNotFound):
		fields["reason"] = "not_found"
	case errors.Is(err, os.ErrPermission):
		fields["reason"] = "permission_denied"
	case errors.Is(err, io.EOF), errors.Is(err, syscall.EPIPE):
		fields["reason"] = "connection_closed"
	case err != nil:
		fields["error_type"] = fmt.Sprintf("%T", err)
	}
	s.diagEvent("agent", event, fields)
}
