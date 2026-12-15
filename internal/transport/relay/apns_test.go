package relay

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func generateTestP8Key(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate P-256 key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal PKCS8 key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	return priv, pemBytes
}

func verifyES256JWT(t *testing.T, jwt string, pub *ecdsa.PublicKey, wantKeyID, wantTeamID string) {
	t.Helper()
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	hdrBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("decode JWT header: %v", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrBytes, &hdr); err != nil {
		t.Fatalf("unmarshal JWT header: %v", err)
	}
	if hdr.Alg != "ES256" || hdr.Kid != wantKeyID {
		t.Fatalf("unexpected JWT header: %+v", hdr)
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode JWT claims: %v", err)
	}
	var claims struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
	}
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		t.Fatalf("unmarshal JWT claims: %v", err)
	}
	if claims.Iss != wantTeamID || claims.Iat <= 0 {
		t.Fatalf("unexpected JWT claims: %+v", claims)
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		t.Fatalf("expected 64-byte IEEE P1363 signature, got len=%d err=%v", len(sigBytes), err)
	}
	r := new(big.Int).SetBytes(sigBytes[0:32])
	s := new(big.Int).SetBytes(sigBytes[32:64])
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, sum[:], r, s) {
		t.Fatal("ES256 JWT signature verification failed")
	}
}

func TestAPNSRelayForwardingJWTCacheAndValidation(t *testing.T) {
	priv, p8 := generateTestP8Key(t)
	now := time.Unix(1763800000, 0)

	var (
		gotPath       string
		gotTopic      string
		gotType       string
		gotPriority   string
		gotExpiration string
		gotAuth       string
		gotBody       map[string]any
		respStatus    = http.StatusOK
		respBody      = ""
	)
	fakeApple := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotTopic = r.Header.Get("apns-topic")
		gotType = r.Header.Get("apns-push-type")
		gotPriority = r.Header.Get("apns-priority")
		gotExpiration = r.Header.Get("apns-expiration")
		gotAuth = r.Header.Get("authorization")
		gotBody = nil
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("apns-id", "apple-uuid-123")
		w.WriteHeader(respStatus)
		if respBody != "" {
			_, _ = w.Write([]byte(respBody))
		}
	}))
	defer fakeApple.Close()

	apnsRelay, err := NewAPNSRelay(APNSConfig{
		KeyID:          "ABC123KEY",
		TeamID:         "SD58V5WA54",
		BundleID:       "app.kong",
		PrivateKeyPEM:  p8,
		AllowSandbox:   true,
		AuthToken:      "secret-relay-token",
		ProdBaseURL:    fakeApple.URL,
		SandboxBaseURL: fakeApple.URL,
		HTTPClient:     fakeApple.Client(),
		Now:            func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("NewAPNSRelay: %v", err)
	}

	h := NewServer(apnsRelay).Handler()

	// 1. /healthz advertises apns=true
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"apns":true`) {
		t.Fatalf("unexpected /healthz: code=%d body=%s", rec.Code, rec.Body.String())
	}

	validToken := strings.Repeat("ab", 32)
	reqObj := APNSLiveActivityRequest{
		Token:       validToken,
		Environment: "production",
		Event:       "start",
		StaleDate:   now.Unix() + 600,
		Alert:       &APNSLiveActivityAlert{Title: "Kong", Body: "Approval needed"},
		ContentState: APNSLiveActivityContentState{
			ActiveCount:    1,
			AttentionCount: 1,
			Phase:          "waiting_for_approval",
			Headline:       "Deploy release",
			Subtitle:       "Approval needed · Kong",
			SessionID:      "sess-1",
			DeepLink:       "kong://session/sess-1",
			HeaderTitle:    "1 active agent",
			AttentionLabel: "1 needs attention",
			CompactLabel:   "Approval",
			StaleLabel:     "Out of date",
			DoneLabel:      "Done",
			Rows: []APNSLiveActivityRow{{
				SessionID:   "sess-1",
				Title:       "Deploy release",
				Project:     "Kong",
				Phase:       "waiting_for_approval",
				StatusLabel: "Approval",
				DeepLink:    "kong://session/sess-1",
			}},
		},
	}
	raw, _ := json.Marshal(reqObj)

	// 2. Unauthorized without bearer token
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/apns/live-activity", bytes.NewReader(raw)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without bearer token, got %d", rec.Code)
	}

	// 3. Valid start push forwards ES256 JWT + liveactivity headers + attributes-type
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/apns/live-activity", bytes.NewReader(raw))
	httpReq.Header.Set("Authorization", "Bearer secret-relay-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httpReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d body=%s", rec.Code, rec.Body.String())
	}
	if gotPath != "/3/device/"+validToken {
		t.Fatalf("unexpected APNs path: %s", gotPath)
	}
	if gotTopic != "app.kong.push-type.liveactivity" || gotType != "liveactivity" {
		t.Fatalf("unexpected APNs headers topic=%q type=%q", gotTopic, gotType)
	}
	if gotPriority != "10" || gotExpiration != "1763800300" {
		t.Fatalf("expected priority=10 and non-zero store-and-forward expiration=1763800300, got priority=%q expiration=%q", gotPriority, gotExpiration)
	}
	if !strings.HasPrefix(gotAuth, "bearer ") {
		t.Fatalf("missing bearer JWT header: %q", gotAuth)
	}
	firstJWT := strings.TrimPrefix(gotAuth, "bearer ")
	verifyES256JWT(t, firstJWT, &priv.PublicKey, "ABC123KEY", "SD58V5WA54")

	aps, _ := gotBody["aps"].(map[string]any)
	if aps["event"] != "start" || aps["attributes-type"] != "KongAgentActivityAttributes" {
		t.Fatalf("unexpected aps payload: %+v", aps)
	}

	// 4. Subsequent push within 45 min reuses cached JWT; after 46 min rotates JWT.
	reqObj.Event = "update"
	raw2, _ := json.Marshal(reqObj)
	httpReq2 := httptest.NewRequest(http.MethodPost, "/v1/apns/live-activity", bytes.NewReader(raw2))
	httpReq2.Header.Set("Authorization", "Bearer secret-relay-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httpReq2)
	if strings.TrimPrefix(gotAuth, "bearer ") != firstJWT {
		t.Fatal("expected cached ES256 JWT reused within TTL")
	}

	now = now.Add(46 * time.Minute)
	httpReq3 := httptest.NewRequest(http.MethodPost, "/v1/apns/live-activity", bytes.NewReader(raw2))
	httpReq3.Header.Set("Authorization", "Bearer secret-relay-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httpReq3)
	if strings.TrimPrefix(gotAuth, "bearer ") == firstJWT {
		t.Fatal("expected ES256 JWT rotated after TTL")
	}

	// 5. Apple 410 Unregistered returns HTTP 410 + unregistered=true so kongd evicts dead token.
	respStatus = http.StatusGone
	respBody = `{"reason":"Unregistered"}`
	httpReq4 := httptest.NewRequest(http.MethodPost, "/v1/apns/live-activity", bytes.NewReader(raw2))
	httpReq4.Header.Set("Authorization", "Bearer secret-relay-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httpReq4)
	if rec.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone for Unregistered token, got %d body=%s", rec.Code, rec.Body.String())
	}
	var out APNSResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if !out.Unregistered || out.Reason != "Unregistered" {
		t.Fatalf("expected unregistered=true reason=Unregistered, got %+v", out)
	}

	// 6. Malicious non-kong deep link is rejected with 400 Bad Request.
	badObj := reqObj
	badObj.ContentState.DeepLink = "https://evil.example/phish"
	rawBad, _ := json.Marshal(badObj)
	httpReqBad := httptest.NewRequest(http.MethodPost, "/v1/apns/live-activity", bytes.NewReader(rawBad))
	httpReqBad.Header.Set("Authorization", "Bearer secret-relay-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httpReqBad)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid deep link, got %d", rec.Code)
	}

	// 7. End event uses shorter 60s expiration window (never 0).
	respStatus = http.StatusOK
	respBody = ""
	endObj := reqObj
	endObj.Event = "end"
	endObj.Timestamp = now.Unix()
	endObj.DismissalDate = now.Unix() + 8
	rawEnd, _ := json.Marshal(endObj)
	httpReqEnd := httptest.NewRequest(http.MethodPost, "/v1/apns/live-activity", bytes.NewReader(rawEnd))
	httpReqEnd.Header.Set("Authorization", "Bearer secret-relay-token")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httpReqEnd)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK for end event, got %d body=%s", rec.Code, rec.Body.String())
	}
	wantEndExp := "1763802820" // (1763800000 + 46*60) + 60
	if gotExpiration != wantEndExp {
		t.Fatalf("expected end event expiration=%s, got %q", wantEndExp, gotExpiration)
	}
}

func TestAlertGoesToTheAppAndReplacesTheBotsLastOne(t *testing.T) {
	_, p8 := generateTestP8Key(t)
	now := time.Unix(1763800000, 0)
	var header http.Header
	var path string
	var body map[string]any
	apple := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header, path, body = r.Header, r.URL.Path, nil
		_ = json.NewDecoder(r.Body).Decode(&body)
	}))
	defer apple.Close()
	apns, err := NewAPNSRelay(APNSConfig{
		KeyID: "ABC123KEY", TeamID: "TEAM123456", PrivateKeyPEM: p8,
		ProdBaseURL: apple.URL, HTTPClient: apple.Client(), Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	post := func(req APNSAlertRequest) (int, APNSResponse) {
		raw, _ := json.Marshal(req)
		rec := httptest.NewRecorder()
		NewServer(apns).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/apns/alert", bytes.NewReader(raw)))
		var out APNSResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	alert := APNSAlertRequest{
		Token: strings.Repeat("ab", 32), Title: "Scout", Body: "The build failed. Want me to fix it?",
		Link: "kong://session/%40home%2Fsess-1", CollapseID: "bot_1a2b",
	}
	if code, out := post(alert); code != http.StatusOK || !out.OK {
		t.Fatalf("alert = %d %+v", code, out)
	}
	if path != "/3/device/"+alert.Token {
		t.Errorf("path = %s", path)
	}
	for name, want := range map[string]string{
		"apns-push-type": "alert", "apns-topic": "app.kong", "apns-collapse-id": "bot_1a2b",
		"apns-priority": "10", "apns-expiration": "1763886400",
	} {
		if got := header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	aps, _ := body["aps"].(map[string]any)
	shown, _ := aps["alert"].(map[string]any)
	if shown["title"] != "Scout" || shown["body"] != alert.Body || aps["thread-id"] != "bot_1a2b" || body["link"] != alert.Link {
		t.Errorf("body = %v", body)
	}

	for reason, change := range map[string]func(*APNSAlertRequest){
		"invalid_token":       func(r *APNSAlertRequest) { r.Token = "nope" },
		"invalid_alert":       func(r *APNSAlertRequest) { r.Body = " " },
		"invalid_deep_link":   func(r *APNSAlertRequest) { r.Link = "https://example.com" },
		"invalid_collapse_id": func(r *APNSAlertRequest) { r.CollapseID = "two words" },
		"sandbox_disabled":    func(r *APNSAlertRequest) { r.Environment = "sandbox" },
		"invalid_environment": func(r *APNSAlertRequest) { r.Environment = "moon" },
	} {
		bad := alert
		change(&bad)
		if code, out := post(bad); code != http.StatusBadRequest || out.Reason != reason {
			t.Errorf("%s: got %d %+v", reason, code, out)
		}
	}
}
