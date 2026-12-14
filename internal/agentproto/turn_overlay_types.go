package agentproto

// SessionEventExtensionOverlay announces an updated display overlay on a TurnItem.
const SessionEventExtensionOverlay = "extension_overlay_updated"

// TranslationPhrase holds one reusable English expression extracted from a reply.
type TranslationPhrase struct {
	Expression string `json:"expression"`
	Meaning    string `json:"meaning"`
	Example    string `json:"example"`
}

// QuestionOptionTranslation holds translated display text for one option of a PendingQuestion.
type QuestionOptionTranslation struct {
	Label       string `json:"label,omitempty"`
	Description string `json:"description,omitempty"`
}

// QuestionTranslation holds translated display text for one PendingQuestion and its options.
type QuestionTranslation struct {
	ID       string                      `json:"id,omitempty"`
	Header   string                      `json:"header,omitempty"`
	Question string                      `json:"question,omitempty"`
	Options  []QuestionOptionTranslation `json:"options,omitempty"`
}

// ElicitationFieldTranslation holds translated display text for one MCP elicitation field.
type ElicitationFieldTranslation struct {
	Name         string   `json:"name,omitempty"`
	Title        string   `json:"title,omitempty"`
	Description  string   `json:"description,omitempty"`
	OptionLabels []string `json:"option_labels,omitempty"`
}

// TurnItemOverlay stores non-polluting display metadata attached to a TurnItem, PendingRequest, or
// AnsweredInputRecord by a Kong-layer feature. Overlays are strictly presentation data and are
// never sent back into agent conversation history or provider option keys.
type TurnItemOverlay struct {
	PluginID          string                        `json:"plugin_id"`
	Kind              string                        `json:"kind"`   // "user_translation" | "assistant_translation" | "request_translation"
	Status            string                        `json:"status"` // "translating" | "ready" | "error"
	SourceLang        string                        `json:"source_lang,omitempty"`
	TargetLang        string                        `json:"target_lang,omitempty"`
	OriginalText      string                        `json:"original_text,omitempty"`
	Translated        string                        `json:"translated_text,omitempty"`
	ReadingText       string                        `json:"reading_text,omitempty"`
	Phrases           []TranslationPhrase           `json:"phrases,omitempty"`
	Reason            string                        `json:"reason,omitempty"`
	Questions         []QuestionTranslation         `json:"questions,omitempty"`
	ElicitationFields []ElicitationFieldTranslation `json:"elicitation_fields,omitempty"`
	AnswerOriginals   map[string][]string           `json:"answer_originals,omitempty"`
	AnswerTranslated  map[string][]string           `json:"answer_translated,omitempty"`
	Error             string                        `json:"error,omitempty"`
	ProviderKey       string                        `json:"provider_key,omitempty"`
	UpdatedAtMs       int64                         `json:"updated_at_ms,omitempty"`
}

func cloneStringSliceMap(src map[string][]string) map[string][]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string][]string, len(src))
	for k, vals := range src {
		dst[k] = append([]string(nil), vals...)
	}
	return dst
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
	if len(o.Questions) > 0 {
		cp.Questions = make([]QuestionTranslation, len(o.Questions))
		for i, q := range o.Questions {
			qc := q
			if len(q.Options) > 0 {
				qc.Options = append([]QuestionOptionTranslation(nil), q.Options...)
			}
			cp.Questions[i] = qc
		}
	}
	if len(o.ElicitationFields) > 0 {
		cp.ElicitationFields = make([]ElicitationFieldTranslation, len(o.ElicitationFields))
		for i, f := range o.ElicitationFields {
			fc := f
			if len(f.OptionLabels) > 0 {
				fc.OptionLabels = append([]string(nil), f.OptionLabels...)
			}
			cp.ElicitationFields[i] = fc
		}
	}
	cp.AnswerOriginals = cloneStringSliceMap(o.AnswerOriginals)
	cp.AnswerTranslated = cloneStringSliceMap(o.AnswerTranslated)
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
