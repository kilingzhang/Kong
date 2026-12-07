package agentproto

// SessionEventExtensionOverlay announces an updated display overlay on a TurnItem.
const SessionEventExtensionOverlay = "extension_overlay_updated"

// TranslationPhrase holds one reusable English expression extracted from a reply.
type TranslationPhrase struct {
	Expression string `json:"expression"`
	Meaning    string `json:"meaning"`
	Example    string `json:"example"`
}

// TurnItemOverlay stores non-polluting display metadata attached to a TurnItem by a Kong-layer feature
// (for example, user prompt original text or assistant bilingual translation). Overlays are strictly
// presentation data and are never sent back into agent conversation history.
type TurnItemOverlay struct {
	PluginID     string              `json:"plugin_id"`
	Kind         string              `json:"kind"`   // "user_translation" | "assistant_translation"
	Status       string              `json:"status"` // "translating" | "ready" | "error"
	SourceLang   string              `json:"source_lang,omitempty"`
	TargetLang   string              `json:"target_lang,omitempty"`
	OriginalText string              `json:"original_text,omitempty"`
	Translated   string              `json:"translated_text,omitempty"`
	ReadingText  string              `json:"reading_text,omitempty"`
	Phrases      []TranslationPhrase `json:"phrases,omitempty"`
	Error        string              `json:"error,omitempty"`
	ProviderKey  string              `json:"provider_key,omitempty"`
	UpdatedAtMs  int64               `json:"updated_at_ms,omitempty"`
}

// Clone returns a deep copy of TurnItemOverlay.
func (o *TurnItemOverlay) Clone() *TurnItemOverlay {
	if o == nil {
		return nil
	}
	cp := *o
	if len(o.Phrases) > 0 {
		cp.Phrases = append([]TranslationPhrase(nil), o.Phrases...)
	}
	return &cp
}

// CloneOverlayMap returns a deep copy of an overlay map.
func CloneOverlayMap(src map[string]*TurnItemOverlay) map[string]*TurnItemOverlay {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]*TurnItemOverlay, len(src))
	for k, v := range src {
		if v != nil {
			dst[k] = v.Clone()
		}
	}
	return dst
}
