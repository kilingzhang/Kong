package relay

import (
	"fmt"
	"net/http"
)

// Server is the push relay (`kong relay serve`): a health check and the APNs
// Live Activity forwarder. Device traffic never passes through it; devices
// relay over the deployed Iroh relays.
type Server struct {
	apns *APNSRelay
}

// NewServer returns the push relay forwarding to apns.
func NewServer(apns *APNSRelay) *Server {
	return &Server{apns: apns}
}

// Handler serves /healthz and /v1/apns/live-activity.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"apns":%t}`+"\n", s.apns != nil)
	})
	mux.HandleFunc("/v1/apns/live-activity", func(w http.ResponseWriter, r *http.Request) {
		if s.apns == nil {
			writeAPNSJSON(w, http.StatusServiceUnavailable, APNSLiveActivityResponse{OK: false, Reason: "apns_not_configured"})
			return
		}
		s.apns.ServeHTTP(w, r)
	})
	return mux
}
