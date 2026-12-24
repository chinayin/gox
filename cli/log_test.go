package cli

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestStartup_LogWith_JSONOutput(t *testing.T) {
	adapter := &mockNamedAdapter{
		mockAdapter: mockAdapter{
			name:    "Minimal Go module proxy for private GitLab SDKs and public modules",
			version: "0.3.2",
			flags: map[string]FlagInfo{
				"config": {Name: "config", Value: "/app/config/config.yaml", Changed: true, Type: "string"},
				"token":  {Name: "token", Value: "mock-secret-token", Changed: true, Type: "string"},
			},
		},
		appName: "goproxy",
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	NewStartupWithAdapter(adapter).
		AutoAddFlags("help", "version").
		AddSection(
			NewSection("Configuration").
				Add("Config", "/app/config/config.yaml").
				Add("Auth Mode", "git").
				Add("Prefix Rules", 2),
		).
		AddEndpoint("HTTP", ":8000").
		AddEndpoint("gRPC", ":9000").
		LogWith(logger)

	raw := strings.TrimSpace(buf.String())
	if strings.Contains(raw, "\n") {
		t.Fatalf("expected single-line JSON log, got:\n%s", raw)
	}
	if strings.Contains(raw, "Ctrl+C") || strings.Contains(raw, "----") {
		t.Errorf("unexpected banner decoration in structured log: %s", raw)
	}
	if strings.Contains(raw, "mock-secret-token") {
		t.Errorf("sensitive flag value leaked in structured log: %s", raw)
	}

	var record map[string]any
	if err := json.Unmarshal([]byte(raw), &record); err != nil {
		t.Fatalf("expected valid JSON output, err=%v, raw=%s", err, raw)
	}

	if record["level"] != "INFO" {
		t.Errorf("level = %v, want INFO", record["level"])
	}
	if record["msg"] != startupLogMessage {
		t.Errorf("msg = %v, want %q", record["msg"], startupLogMessage)
	}
	if record["app"] != "goproxy" {
		t.Errorf("app = %v, want goproxy", record["app"])
	}
	if record["version"] != "0.3.2" {
		t.Errorf("version = %v, want 0.3.2", record["version"])
	}
	if _, ok := record["command"].(string); !ok {
		t.Errorf("expected command string field, got %T", record["command"])
	}

	params, ok := record["parameters"].(map[string]any)
	if !ok {
		t.Fatalf("expected parameters group, got %#v", record["parameters"])
	}
	if params["config"] != "/app/config/config.yaml" {
		t.Errorf("parameters.config = %v, want /app/config/config.yaml", params["config"])
	}
	if params["token"] != maskedValue {
		t.Errorf("parameters.token = %v, want %s", params["token"], maskedValue)
	}

	cfg, ok := record["configuration"].(map[string]any)
	if !ok {
		t.Fatalf("expected configuration group, got %#v", record["configuration"])
	}
	if cfg["auth_mode"] != "git" {
		t.Errorf("configuration.auth_mode = %v, want git", cfg["auth_mode"])
	}
	if cfg["prefix_rules"] != float64(2) {
		t.Errorf("configuration.prefix_rules = %v, want 2", cfg["prefix_rules"])
	}

	endpoints, ok := record["endpoints"].(map[string]any)
	if !ok {
		t.Fatalf("expected endpoints group, got %#v", record["endpoints"])
	}
	if endpoints["http"] != ":8000" {
		t.Errorf("endpoints.http = %v, want :8000", endpoints["http"])
	}
	if endpoints["grpc"] != ":9000" {
		t.Errorf("endpoints.grpc = %v, want :9000", endpoints["grpc"])
	}
}

func TestStartup_Log_UsesDefaultLogger(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	NewStartup("demo-svc", "1.0.0").
		AddEndpoint("HTTP", ":8080").
		Log()

	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &record); err != nil {
		t.Fatalf("expected valid JSON output, err=%v, raw=%s", err, buf.String())
	}
	if record["app"] != "demo-svc" {
		t.Errorf("app = %v, want demo-svc", record["app"])
	}
	if record["version"] != "1.0.0" {
		t.Errorf("version = %v, want 1.0.0", record["version"])
	}
}

func TestStartup_LogWith_NilLoggerFallsBackToDefault(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	NewStartup("fallback-svc", "2.0.0").LogWith(nil)

	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &record); err != nil {
		t.Fatalf("expected valid JSON output, err=%v, raw=%s", err, buf.String())
	}
	if record["app"] != "fallback-svc" {
		t.Errorf("app = %v, want fallback-svc", record["app"])
	}
}

func TestStartup_Attrs_EdgeCases(t *testing.T) {
	adapter := &mockNamedAdapter{
		mockAdapter: mockAdapter{name: "FallbackName", version: "1.0.0"},
		appName:     "", // 空短名时应回退到 s.name
	}

	s := NewStartupWithAdapter(adapter).
		AddSection(nil).
		AddSection(NewSection("Empty")).
		AddSection(NewSection("   ").Add("Port", 8080).Add("   ", "ignored")).
		AddSection(NewSection("AllBlank").Add("---", "ignored")).
		AddEndpoint("   ", ":9999")

	var buf bytes.Buffer
	s.LogWith(slog.New(slog.NewJSONHandler(&buf, nil)))

	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &record); err != nil {
		t.Fatalf("expected valid JSON output, err=%v, raw=%s", err, buf.String())
	}

	if record["app"] != "FallbackName" {
		t.Errorf("app = %v, want FallbackName", record["app"])
	}
	if _, exists := record["empty"]; exists {
		t.Errorf("empty section should be omitted: %#v", record)
	}
	if _, exists := record["allblank"]; exists {
		t.Errorf("all-blank-key section should be omitted: %#v", record)
	}
	if _, exists := record["endpoints"]; exists {
		t.Errorf("all-blank-name endpoints should be omitted: %#v", record)
	}

	sec, ok := record["section"].(map[string]any)
	if !ok {
		t.Fatalf("expected fallback 'section' group, got %#v", record["section"])
	}
	if sec["port"] != float64(8080) {
		t.Errorf("section.port = %v, want 8080", sec["port"])
	}
	if len(sec) != 1 {
		t.Errorf("expected 1 item in section group, got %#v", sec)
	}
}

func TestNormalizeKey(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{name: "title case with space", input: "Auth Mode", expected: "auth_mode"},
		{name: "multi word", input: "Private Git Proxy", expected: "private_git_proxy"},
		{name: "uppercase acronym", input: "HTTP", expected: "http"},
		{name: "mixed acronym", input: "gRPC", expected: "grpc"},
		{name: "kebab case", input: "ca-dir", expected: "ca_dir"},
		{name: "slash and spaces", input: "  Public / Proxy  ", expected: "public_proxy"},
		{name: "already snake case", input: "prefix_rules", expected: "prefix_rules"},
		{name: "with digits", input: "API v2 Port", expected: "api_v2_port"},
		{name: "unicode letters preserved", input: "配置", expected: "配置"},
		{name: "only separators", input: " --- / ", expected: ""},
		{name: "empty", input: "", expected: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := normalizeKey(tt.input); got != tt.expected {
				t.Errorf("normalizeKey(%q) = %q, want %q", tt.input, got, tt.expected)
			}
		})
	}
}

// mockNamedAdapter 同时实现 CommandAdapter 与 AppNamer，用于测试短名优先逻辑
type mockNamedAdapter struct {
	mockAdapter
	appName string
}

func (m *mockNamedAdapter) GetAppName() string {
	return m.appName
}
