//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"encoding/json"
	"io"
	"kong/internal/agentproto"
	"math"
	"sort"
	"strconv"
	"strings"
)

// ParseMCPElicitationFields extracts UI form fields from a standard MCP elicitation schema,
// falling back to a raw JSON schema when no typed properties are supplied.
func ParseMCPElicitationFields(mode string, stdProps map[string]any, stdRequired []string, rawSchema json.RawMessage) []agentproto.ElicitationField {
	var (
		props        map[string]any
		requiredList []string
		orderedKeys  []string
	)

	if len(stdProps) > 0 {
		props = stdProps
		requiredList = append([]string(nil), stdRequired...)
	} else if trimmed := bytes.TrimSpace(rawSchema); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		var root map[string]any
		if err := dec.Decode(&root); err != nil {
			return nil
		}
		if rawProps, ok := root["properties"].(map[string]any); ok {
			props = rawProps
		}
		requiredList = schemaStringSlice(root["required"])
		orderedKeys = orderedObjectKeysFromRaw(trimmed, "properties")
	}
	if len(props) == 0 {
		return nil
	}

	reqSet := make(map[string]bool, len(requiredList))
	for _, k := range requiredList {
		reqSet[k] = true
	}

	seen := make(map[string]bool, len(props))
	if len(orderedKeys) == 0 {
		for _, k := range requiredList {
			if _, ok := props[k]; ok && !seen[k] {
				seen[k] = true
				orderedKeys = append(orderedKeys, k)
			}
		}
	} else {
		validOrder := make([]string, 0, len(orderedKeys))
		for _, k := range orderedKeys {
			if _, ok := props[k]; ok && !seen[k] {
				seen[k] = true
				validOrder = append(validOrder, k)
			}
		}
		orderedKeys = validOrder
	}
	if len(orderedKeys) < len(props) {
		rest := make([]string, 0, len(props)-len(orderedKeys))
		for k := range props {
			if !seen[k] {
				rest = append(rest, k)
			}
		}
		sort.Strings(rest)
		orderedKeys = append(orderedKeys, rest...)
	}

	_ = mode
	fields := make([]agentproto.ElicitationField, 0, len(orderedKeys))
	for _, name := range orderedKeys {
		f, ok := parseMcpPropertyField(name, reqSet[name], props[name])
		if ok {
			fields = append(fields, f)
		}
	}
	return fields
}

func parseMcpPropertyField(name string, required bool, raw any) (agentproto.ElicitationField, bool) {
	prop, ok := raw.(map[string]any)
	if !ok || prop == nil {
		return agentproto.ElicitationField{}, false
	}

	fieldType := extractSchemaType(prop["type"])
	title, _ := schemaString(prop["title"])
	desc, _ := schemaString(prop["description"])
	format, _ := schemaString(prop["format"])
	writeOnly, _ := schemaBool(prop["writeOnly"])

	options := parseSchemaOptions(prop)
	if fieldType == "array" && len(options) == 0 {
		if itemsMap, ok := prop["items"].(map[string]any); ok {
			options = parseSchemaOptions(itemsMap)
		}
	}
	if fieldType == "" {
		if prop["items"] != nil {
			fieldType = "array"
		} else {
			fieldType = "string"
		}
	}

	var defVals []string
	if defRaw, exists := prop["default"]; exists && defRaw != nil {
		if arr, ok := defRaw.([]any); ok {
			for _, el := range arr {
				if s, ok := schemaScalarString(fieldType, el); ok && s != "" {
					defVals = append(defVals, s)
				}
			}
		} else if s, ok := schemaScalarString(fieldType, defRaw); ok {
			defVals = []string{s}
		}
	}

	var minVal, maxVal *float64
	if v, ok := schemaNumber(prop["minimum"]); ok {
		minVal = &v
	}
	if v, ok := schemaNumber(prop["maximum"]); ok {
		maxVal = &v
	}
	var minLen, maxLen *int
	if v, ok := schemaInt(prop["minLength"]); ok {
		minLen = &v
	}
	if v, ok := schemaInt(prop["maxLength"]); ok {
		maxLen = &v
	}
	var minItems, maxItems *int
	if v, ok := schemaInt(prop["minItems"]); ok {
		minItems = &v
	}
	if v, ok := schemaInt(prop["maxItems"]); ok {
		maxItems = &v
	}

	isSecret := fieldType == "string" && len(options) == 0 &&
		(strings.EqualFold(format, "password") || writeOnly || isSecretElicitationFieldName(name))

	return agentproto.ElicitationField{
		Name:        name,
		Title:       title,
		Description: desc,
		Type:        fieldType,
		Format:      format,
		Required:    required,
		IsSecret:    isSecret,
		Options:     options,
		Default:     defVals,
		MinValue:    minVal,
		MaxValue:    maxVal,
		MinLength:   minLen,
		MaxLength:   maxLen,
		MinItems:    minItems,
		MaxItems:    maxItems,
	}, true
}

func parseSchemaOptions(m map[string]any) []agentproto.ElicitationOption {
	if m == nil {
		return nil
	}
	if enumRaw, ok := m["enum"].([]any); ok && len(enumRaw) > 0 {
		enumNames, _ := m["enumNames"].([]any)
		opts := make([]agentproto.ElicitationOption, 0, len(enumRaw))
		for i, item := range enumRaw {
			val, ok := schemaScalarString("string", item)
			if !ok {
				continue
			}
			label := val
			if i < len(enumNames) {
				if lbl, ok := schemaString(enumNames[i]); ok && strings.TrimSpace(lbl) != "" {
					label = lbl
				}
			}
			opts = append(opts, agentproto.ElicitationOption{Value: val, Label: label})
		}
		if len(opts) > 0 {
			return opts
		}
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		if list, ok := m[key].([]any); ok && len(list) > 0 {
			opts := make([]agentproto.ElicitationOption, 0, len(list))
			for _, item := range list {
				obj, ok := item.(map[string]any)
				if !ok {
					continue
				}
				val, ok := schemaScalarString("string", obj["const"])
				if !ok {
					continue
				}
				lbl, _ := schemaString(obj["title"])
				if strings.TrimSpace(lbl) == "" {
					lbl = val
				}
				opts = append(opts, agentproto.ElicitationOption{Value: val, Label: lbl})
			}
			if len(opts) > 0 {
				return opts
			}
		}
	}
	return nil
}

func extractSchemaType(v any) string {
	if s, ok := schemaString(v); ok {
		return strings.ToLower(strings.TrimSpace(s))
	}
	if arr, ok := v.([]any); ok {
		for _, item := range arr {
			if s, ok := schemaString(item); ok {
				norm := strings.ToLower(strings.TrimSpace(s))
				if norm != "" && norm != "null" {
					return norm
				}
			}
		}
	}
	return ""
}

func isSecretElicitationFieldName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	if lower == "" {
		return false
	}
	for _, tok := range []string{"password", "passwd", "secret", "apikey", "api_key", "access_token", "auth_token", "private_key", "bearer_token"} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return lower == "token" || strings.HasSuffix(lower, "_token")
}

func orderedObjectKeysFromRaw(raw json.RawMessage, targetField string) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil
	}
	for dec.More() {
		kTok, err := dec.Token()
		if err != nil {
			return nil
		}
		key, _ := kTok.(string)
		if key == targetField {
			openTok, err := dec.Token()
			if err != nil || openTok != json.Delim('{') {
				return nil
			}
			var keys []string
			for dec.More() {
				fkTok, err := dec.Token()
				if err != nil {
					return keys
				}
				if fk, ok := fkTok.(string); ok {
					keys = append(keys, fk)
				}
				var discard json.RawMessage
				if err := dec.Decode(&discard); err != nil {
					return keys
				}
			}
			_, _ = dec.Token()
			return keys
		}
		var discard json.RawMessage
		if err := dec.Decode(&discard); err != nil && err != io.EOF {
			return nil
		}
	}
	return nil
}

func schemaString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func schemaBool(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func schemaStringSlice(v any) []string {
	switch src := v.(type) {
	case []string:
		return append([]string(nil), src...)
	case []any:
		out := make([]string, 0, len(src))
		for _, item := range src {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func schemaNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func schemaInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		if f, err := n.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int(f), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func schemaScalarString(fieldType string, v any) (string, bool) {
	switch val := v.(type) {
	case string:
		return val, true
	case bool:
		return strconv.FormatBool(val), true
	case json.Number:
		return val.String(), true
	case float64:
		if fieldType == "integer" && !math.IsNaN(val) && !math.IsInf(val, 0) && val == math.Trunc(val) {
			return strconv.FormatInt(int64(val), 10), true
		}
		return strconv.FormatFloat(val, 'g', -1, 64), true
	case int:
		return strconv.Itoa(val), true
	case int64:
		return strconv.FormatInt(val, 10), true
	default:
		return "", false
	}
}

// CoerceMCPElicitationContent converts UI answers into MCP form elicitation field values.
func CoerceMCPElicitationContent(fields []agentproto.ElicitationField, answers map[string][]string) map[string]any {
	return coerceMcpElicitationContent(fields, answers)
}

func coerceMcpElicitationContent(fields []agentproto.ElicitationField, answers map[string][]string) map[string]any {
	if len(fields) == 0 {
		if len(answers) == 0 {
			return nil
		}
		content := make(map[string]any, len(answers))
		for k, v := range answers {
			if len(v) == 1 {
				content[k] = v[0]
			} else if len(v) > 1 {
				content[k] = append([]string(nil), v...)
			}
		}
		return content
	}

	content := make(map[string]any, len(fields))
	handled := make(map[string]bool, len(fields))
	for _, f := range fields {
		handled[f.Name] = true
		vals, hasKey := answers[f.Name]
		switch f.Type {
		case "boolean":
			effective := vals
			if !hasKey && len(f.Default) > 0 {
				effective = f.Default
			}
			if len(effective) == 0 {
				if f.Required {
					content[f.Name] = false
				}
				continue
			}
			s := strings.TrimSpace(effective[0])
			content[f.Name] = strings.EqualFold(s, "true") || s == "1"
		case "integer":
			raw := ""
			if len(vals) > 0 {
				raw = strings.TrimSpace(vals[0])
			} else if !hasKey && len(f.Default) > 0 {
				raw = strings.TrimSpace(f.Default[0])
			}
			if raw == "" {
				continue
			}
			if iv, err := strconv.ParseInt(raw, 10, 64); err == nil {
				content[f.Name] = iv
			} else if fv, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) && fv == math.Trunc(fv) {
				content[f.Name] = int64(fv)
			}
		case "number":
			raw := ""
			if len(vals) > 0 {
				raw = strings.TrimSpace(vals[0])
			} else if !hasKey && len(f.Default) > 0 {
				raw = strings.TrimSpace(f.Default[0])
			}
			if raw == "" {
				continue
			}
			if fv, err := strconv.ParseFloat(raw, 64); err == nil && !math.IsNaN(fv) && !math.IsInf(fv, 0) {
				content[f.Name] = fv
			}
		case "array":
			src := vals
			if !hasKey && len(f.Default) > 0 {
				src = f.Default
			}
			var items []string
			if len(f.Options) == 0 && len(src) == 1 && strings.Contains(src[0], ",") {
				for _, part := range strings.Split(src[0], ",") {
					if trimmed := strings.TrimSpace(part); trimmed != "" {
						items = append(items, trimmed)
					}
				}
			} else {
				for _, s := range src {
					if strings.TrimSpace(s) != "" {
						items = append(items, s)
					}
				}
			}
			if len(items) > 0 {
				content[f.Name] = items
			} else if f.Required {
				content[f.Name] = []string{}
			}
		default:
			raw := ""
			if len(vals) > 0 {
				raw = vals[0]
				if !f.IsSecret {
					raw = strings.TrimSpace(raw)
				}
			} else if !hasKey && len(f.Default) > 0 {
				raw = f.Default[0]
			}
			if raw == "" && !f.Required {
				continue
			}
			content[f.Name] = raw
		}
	}
	for k, v := range answers {
		if handled[k] {
			continue
		}
		if len(v) == 1 {
			content[k] = v[0]
		} else if len(v) > 1 {
			content[k] = append([]string(nil), v...)
		}
	}
	return content
}
