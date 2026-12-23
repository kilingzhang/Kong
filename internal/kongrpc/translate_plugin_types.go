package kongrpc

import (
	"kong/internal/agentproto"
	"kong/internal/translate"
)

const TranslationPluginID = "translation"

type TranslationModelsInput struct {
	ProviderID string `json:"provider_id,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
}

type TranslationModelsOutput struct {
	Models             []string `json:"models,omitempty"`
	AutoResolvedModel  string   `json:"auto_resolved_model,omitempty"`
	BaseURL            string   `json:"base_url,omitempty"`
	BorrowedFromNodeID string   `json:"borrowed_from_node_id,omitempty"`
}

type TranslationTestInput struct {
	ProviderID string `json:"provider_id,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
	Model      string `json:"model,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
}

type TranslationTestOutput struct {
	OK                 bool     `json:"ok"`
	Models             []string `json:"models,omitempty"`
	Model              string   `json:"model,omitempty"`
	BaseURL            string   `json:"base_url,omitempty"`
	BorrowedFromNodeID string   `json:"borrowed_from_node_id,omitempty"`
	Error              string   `json:"error,omitempty"`
}

type TranslationRetranslateInput struct {
	SessionID     string                          `json:"session_id"`
	ItemID        string                          `json:"item_id"`
	Text          string                          `json:"text,omitempty"`
	AnsweredInput *agentproto.AnsweredInputRecord `json:"answered_input,omitempty"`
	Force         bool                            `json:"force,omitempty"`
}

type TranslationRetranslateRequestInput struct {
	SessionID     string                          `json:"session_id"`
	RequestID     string                          `json:"request_id,omitempty"`
	Request       *agentproto.PendingRequest      `json:"request,omitempty"`
	AnsweredInput *agentproto.AnsweredInputRecord `json:"answered_input,omitempty"`
	Force         bool                            `json:"force,omitempty"`
}

type TranslationCancelInput struct {
	SessionID string `json:"session_id"`
	ItemID    string `json:"item_id"`
}

type TranslationCancelOutput struct {
	Canceled bool `json:"canceled"`
}

type MeshTranslateInvokeInput struct {
	Op          string                   `json:"op"` // "to_english" | "analyze_chinese"
	Text        string                   `json:"text"`
	Batch       []translate.BatchSegment `json:"batch,omitempty"`
	ContextHint string                   `json:"context_hint,omitempty"`
	// Document says Batch is consecutive pieces of one Markdown document. Each
	// is cached on its own, and one that could not be translated comes back
	// "". A server from before it answers the batch as any other.
	Document bool `json:"document,omitempty"`
	Learning bool `json:"learning,omitempty"`
	Force    bool `json:"force,omitempty"`
}

type MeshTranslateInvokeOutput struct {
	Translated      string                         `json:"translated,omitempty"`
	BatchTranslated []string                       `json:"batch_translated,omitempty"`
	ReadingText     string                         `json:"reading_text,omitempty"`
	Phrases         []agentproto.TranslationPhrase `json:"phrases,omitempty"`
	ProviderKey     string                         `json:"provider_key,omitempty"`
	Model           string                         `json:"model,omitempty"`
	ProviderNodeID  string                         `json:"provider_node_id,omitempty"`
	Cached          bool                           `json:"cached,omitempty"`
}

type TranslationCacheStatsOutput struct {
	Entries int64 `json:"entries"`
}

type TranslationCacheClearOutput struct {
	Cleared int64 `json:"cleared"`
}

type SessionOverlayUpdatedEvent struct {
	SessionID string                     `json:"session_id"`
	ItemID    string                     `json:"item_id,omitempty"`
	Overlay   agentproto.TurnItemOverlay `json:"overlay"`
}
