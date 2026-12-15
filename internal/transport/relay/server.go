package relay

import (
	"fmt"
	"net/http"
)

// Server is the push relay (`kong relay serve`): a health check and the APNs
// forwarder of Live Activities and bot alerts. Device traffic never passes through it; devices
// relay over the deployed Iroh relays.
type Server struct {
	apns *APNSRelay
}

// NewServer returns the push relay forwarding to apns.
func NewServer(apns *APNSRelay) *Server {
	return &Server{apns: apns}
}

// Handler serves /healthz, /v1/apns/live-activity, and /v1/apns/alert.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"ok":true,"apns":%t}`+"\n", s.apns != nil)
	})
	push := func(serve func(*APNSRelay, http.ResponseWriter, *http.Request)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.apns == nil {
				writeAPNSJSON(w, http.StatusServiceUnavailable, APNSResponse{OK: false, Reason: "apns_not_configured"})
				return
			}
			serve(s.apns, w, r)
		}
	}
	mux.HandleFunc("/v1/apns/live-activity", push((*APNSRelay).ServeLiveActivity))
	mux.HandleFunc("/v1/apns/alert", push((*APNSRelay).ServeAlert))
	return mux
}
