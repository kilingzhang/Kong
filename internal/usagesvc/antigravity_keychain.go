package usagesvc

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

const (
	agyKeychainCanonicalPath = "keychain:gemini:antigravity"
	agyKeychainClientID      = "1071006060591-tmhssin2h21lcre235vtolojh4g403ep.apps.googleusercontent.com"
	agyKeychainClientSecret  = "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"
)

type antigravityKeychainToken struct {
	AccessToken     string          `json:"access_token"`
	RefreshToken    string          `json:"refresh_token"`
	ProjectID       string          `json:"project_id"`
	Expiry          string          `json:"expiry"`
	ExpiryTimestamp json.RawMessage `json:"expiry_timestamp"`
}

type antigravityKeychainDocument struct {
	Token           *antigravityKeychainToken `json:"token"`
	AccessToken     string                    `json:"access_token"`
	RefreshToken    string                    `json:"refresh_token"`
	ProjectID       string                    `json:"project_id"`
	Expiry          string                    `json:"expiry"`
	ExpiryTimestamp json.RawMessage           `json:"expiry_timestamp"`
	AuthMethod      string                    `json:"auth_method"`
	IDTokenEmail    string                    `json:"id_token_email"`
	Email           string                    `json:"email"`
	WriterID        string                    `json:"writer_id"`
}

func parseAntigravityKeychainCandidate(raw string) (agyTokenCandidate, error) {
	payload := strings.TrimSpace(raw)
	if payload == "" {
		return agyTokenCandidate{}, errors.New("empty Antigravity Keychain credential")
	}
	if strings.HasPrefix(payload, "go-keyring-base64:") {
		encoded := strings.TrimSpace(strings.TrimPrefix(payload, "go-keyring-base64:"))
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			decoded, err = base64.RawStdEncoding.DecodeString(encoded)
		}
		if err != nil {
			return agyTokenCandidate{}, errors.New("decode Antigravity Keychain credential")
		}
		payload = strings.TrimSpace(string(decoded))
	}

	var doc antigravityKeychainDocument
	if err := json.Unmarshal([]byte(payload), &doc); err != nil {
		return agyTokenCandidate{}, errors.New("decode Antigravity Keychain credential JSON")
	}
	token := antigravityKeychainToken{
		AccessToken:     strings.TrimSpace(doc.AccessToken),
		RefreshToken:    strings.TrimSpace(doc.RefreshToken),
		ProjectID:       strings.TrimSpace(doc.ProjectID),
		Expiry:          strings.TrimSpace(doc.Expiry),
		ExpiryTimestamp: doc.ExpiryTimestamp,
	}
	if doc.Token != nil {
		token.AccessToken = firstNonEmptyTrimmed(doc.Token.AccessToken, token.AccessToken)
		token.RefreshToken = firstNonEmptyTrimmed(doc.Token.RefreshToken, token.RefreshToken)
		token.ProjectID = firstNonEmptyTrimmed(doc.Token.ProjectID, token.ProjectID)
		token.Expiry = firstNonEmptyTrimmed(doc.Token.Expiry, token.Expiry)
		if len(doc.Token.ExpiryTimestamp) > 0 {
			token.ExpiryTimestamp = doc.Token.ExpiryTimestamp
		}
	}
	if token.AccessToken == "" && token.RefreshToken == "" {
		return agyTokenCandidate{}, errors.New("Antigravity Keychain credential has no token")
	}

	expiryDateMs := parseAgyExpiryTimestamp(token.ExpiryTimestamp)
	if expiryDateMs == 0 && token.Expiry != "" {
		expiryDateMs = parseTimeMs(token.Expiry)
	}

	accountKeyHint := ""
	if writerID := strings.TrimSpace(doc.WriterID); writerID != "" {
		accountKeyHint = sha256HexString("antigravity-writer\x00" + writerID)
	}
	return agyTokenCandidate{
		canonicalPath:  agyKeychainCanonicalPath,
		authMethod:     normalizeAgyKeychainAuthMethod(doc.AuthMethod),
		clientID:       agyKeychainClientID,
		clientSecret:   agyKeychainClientSecret,
		refreshToken:   token.RefreshToken,
		accessToken:    token.AccessToken,
		expiryDateMs:   expiryDateMs,
		projectID:      token.ProjectID,
		email:          firstNonEmptyTrimmed(doc.IDTokenEmail, doc.Email),
		accountKeyHint: accountKeyHint,
	}, nil
}

func parseAgyExpiryTimestamp(raw json.RawMessage) int64 {
	value := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if value == "" || value == "null" {
		return 0
	}
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	if n <= 10_000_000_000 {
		return n * 1000
	}
	return n
}

func normalizeAgyKeychainAuthMethod(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "oauth-business", "business", "enterprise":
		return "oauth-business"
	default:
		return "oauth-personal"
	}
}

func firstNonEmptyTrimmed(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
