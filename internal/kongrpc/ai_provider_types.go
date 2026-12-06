package kongrpc

type AIProviderModelsInput struct {
	ProviderID string `json:"provider_id,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
}

type AIProviderModelsOutput struct {
	Models            []string `json:"models,omitempty"`
	AutoResolvedModel string   `json:"auto_resolved_model,omitempty"`
	BaseURL           string   `json:"base_url,omitempty"`
}

type AIProviderTestInput struct {
	ProviderID string `json:"provider_id,omitempty"`
	Protocol   string `json:"protocol,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
	Model      string `json:"model,omitempty"`
	APIKey     string `json:"api_key,omitempty"`
}

type AIProviderTestOutput struct {
	OK        bool     `json:"ok"`
	Models    []string `json:"models,omitempty"`
	Model     string   `json:"model,omitempty"`
	BaseURL   string   `json:"base_url,omitempty"`
	LatencyMs int64    `json:"latency_ms,omitempty"`
	Error     string   `json:"error,omitempty"`
}

type SystemOneTestInput struct {
	Endpoint  string `json:"endpoint,omitempty"`
	Model     string `json:"model,omitempty"`
	Token     string `json:"token,omitempty"`
	TimeoutMs int    `json:"timeout_ms,omitempty"`
}

type SystemOneTestOutput struct {
	OK        bool   `json:"ok"`
	Endpoint  string `json:"endpoint,omitempty"`
	Model     string `json:"model,omitempty"`
	LatencyMs int64  `json:"latency_ms,omitempty"`
	Error     string `json:"error,omitempty"`
}
