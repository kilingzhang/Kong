package kongrpc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProxyNodeFileDownloadRoutesIngressAndMeshNode(t *testing.T) {
	var gotPath, gotQuery, gotMethod, gotRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query().Get("path")
		gotMethod = r.Method
		gotRange = r.Header.Get("Range")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write([]byte("body{margin:0}"))
		}
	}))
	defer srv.Close()

	cli := &Client{endpoint: srv.URL}

	// Mesh peer node routes through /api/mesh/node/<nodeID>/api/fs/download.
	req := httptest.NewRequest(http.MethodGet, "kong-file://tok/style.css", nil)
	req.Header.Set("Range", "bytes=0-13")
	rec := httptest.NewRecorder()
	if err := cli.ProxyNodeFileDownload(context.Background(), rec, req, "dev-remote", "/Users/dev/p1/style.css"); err != nil {
		t.Fatalf("mesh ProxyNodeFileDownload: %v", err)
	}
	if gotPath != "/api/mesh/node/dev-remote/api/fs/download" || gotQuery != "/Users/dev/p1/style.css" || gotMethod != http.MethodGet || gotRange != "bytes=0-13" {
		t.Fatalf("mesh request = (%q, %q, %q, %q)", gotPath, gotQuery, gotMethod, gotRange)
	}
	if rec.Code != http.StatusOK || rec.Body.String() != "body{margin:0}" || rec.Header().Get("Content-Type") != "text/css; charset=utf-8" {
		t.Fatalf("mesh response = (%d, %q, %q)", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	// Local/ingress node uses /api/fs/download directly and supports HEAD.
	headReq := httptest.NewRequest(http.MethodHead, "kong-file://tok/style.css", nil)
	headRec := httptest.NewRecorder()
	if err := cli.ProxyNodeFileDownload(context.Background(), headRec, headReq, "", "/Users/dev/p1/style.css"); err != nil {
		t.Fatalf("ingress HEAD ProxyNodeFileDownload: %v", err)
	}
	if gotPath != "/api/fs/download" || gotMethod != http.MethodHead || headRec.Body.Len() != 0 {
		t.Fatalf("ingress HEAD = (%q, %q, bodyLen=%d)", gotPath, gotMethod, headRec.Body.Len())
	}
}
