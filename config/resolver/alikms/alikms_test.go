package alikms

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	kms20160120 "github.com/alibabacloud-go/kms-20160120/v3/client"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/chinayin/gox/config"
)

type mockKMSClient struct {
	data   map[string]string // key = secretName + "@" + stage
	err    error
	calls  atomic.Int32
	closed atomic.Int32
}

func (m *mockKMSClient) GetSecretValue(req *kms20160120.GetSecretValueRequest) (*kms20160120.GetSecretValueResponse, error) {
	m.calls.Add(1)
	if m.err != nil {
		return nil, m.err
	}
	key := tea.StringValue(req.SecretName) + "@" + tea.StringValue(req.VersionStage)
	val, ok := m.data[key]
	if !ok {
		return nil, &tea.SDKError{
			Code:       tea.String("Rejected.NotFound"),
			StatusCode: tea.Int(404),
			Data:       tea.String("mock-sensitive-raw-response-body"),
		}
	}
	return &kms20160120.GetSecretValueResponse{
		Body: &kms20160120.GetSecretValueResponseBody{
			SecretData: tea.String(val),
		},
	}, nil
}

func (m *mockKMSClient) Close() error {
	m.closed.Add(1)
	return nil
}

func TestParseTarget_PrefixAndRFC3986(t *testing.T) {
	tests := []struct {
		name      string
		prefix    string
		target    string
		wantName  string
		wantStage string
		wantKey   string
		wantErr   bool
	}{
		{
			name:      "relative with prod prefix",
			prefix:    "prod/",
			target:    "db/core/order_rw#AccountPassword",
			wantName:  "prod/db/core/order_rw",
			wantStage: defaultStage,
			wantKey:   "AccountPassword",
		},
		{
			name:      "relative with region prefix aws-sg-prod",
			prefix:    "aws-sg-prod/",
			target:    "db/core/order_rw?version=ACSPrevious#AccountName",
			wantName:  "aws-sg-prod/db/core/order_rw",
			wantStage: "ACSPrevious",
			wantKey:   "AccountName",
		},
		{
			name:      "absolute path skips prefix",
			prefix:    "prod/",
			target:    "/shared/ai/ocr#api_key",
			wantName:  "shared/ai/ocr",
			wantStage: defaultStage,
			wantKey:   "api_key",
		},
		{
			name:      "empty prefix keeps exact name",
			prefix:    "",
			target:    "uat/wecom/msgaudit#corpsecret",
			wantName:  "uat/wecom/msgaudit",
			wantStage: defaultStage,
			wantKey:   "corpsecret",
		},
		{
			name:    "reject path traversal",
			prefix:  "dev/",
			target:  "../prod/db/order_rw#AccountPassword",
			wantErr: true,
		},
		{
			name:    "reject empty target",
			prefix:  "prod/",
			target:  "   ",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseTarget(tt.target, tt.prefix)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseTarget() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got.secretName != tt.wantName || got.versionStage != tt.wantStage || got.jsonKey != tt.wantKey {
				t.Errorf("parseTarget() = %+v, want (%q, %q, %q)", got, tt.wantName, tt.wantStage, tt.wantKey)
			}
		})
	}
}

func TestResolver_WithLoader_DSNInlineAndScopedDedup(t *testing.T) {
	mockClient := &mockKMSClient{
		data: map[string]string{
			"prod/db/core/order_rw@ACSCurrent": `{"AccountName":"mock-rw-user","AccountPassword":"mock-rw-password","MaxConn":1234567890123456789}`,
			"shared/ai/ocr@ACSCurrent":         `{"api_key":"mock-shared-key"}`,
		},
	}

	res, err := NewResolver(Config{ //nolint:gosec // 测试用模拟 ClientKey 配置
		Endpoint:          "kst-demo.cryptoservice.kms.aliyuncs.com",
		ClientKeyFile:     "/tmp/mock-client-key.json",
		ClientKeyPassword: "mock-client-key-password",
		Prefix:            "prod",
	})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	res.builder = func(_ Config) (secretClient, func(), error) {
		return mockClient, nil, nil
	}
	defer res.Close()

	type svcCfg struct {
		DSN    string `mapstructure:"dsn"`
		BigNum string `mapstructure:"big_num"`
		OCRKey string `mapstructure:"ocr_key"`
	}

	yamlData := []byte(`
dsn: "mysql://${kms:db/core/order_rw#AccountName}:${kms:db/core/order_rw#AccountPassword}@rm-bp1.mysql.rds.aliyuncs.com:3306/order_db"
big_num: "${kms:db/core/order_rw#MaxConn}"
ocr_key: "${kms:/shared/ai/ocr#api_key}"
`)

	loader := config.NewLoader(
		config.WithDefaultYAML(yamlData),
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithResolver(res),
		config.WithStrictKeys(),
	)

	var cfg svcCfg
	if err := loader.LoadContext(context.Background(), "", &cfg); err != nil {
		t.Fatalf("LoadContext() error = %v", err)
	}

	wantDSN := "mysql://mock-rw-user:mock-rw-password@rm-bp1.mysql.rds.aliyuncs.com:3306/order_db" //nolint:gosec // 测试用 mock DSN
	if cfg.DSN != wantDSN {
		t.Errorf("DSN = %q, want %q", cfg.DSN, wantDSN)
	}
	// JSON UseNumber() 保留 64 位整数不失真
	if cfg.BigNum != "1234567890123456789" {
		t.Errorf("BigNum = %q, want 1234567890123456789", cfg.BigNum)
	}
	if cfg.OCRKey != "mock-shared-key" {
		t.Errorf("OCRKey = %q, want mock-shared-key", cfg.OCRKey)
	}
	// prod/db/core/order_rw 被引用 3 次，单次加载只发 1 次 RPC + shared/ai/ocr 1 次 = 总计 2 次
	if got := mockClient.calls.Load(); got != 2 {
		t.Errorf("KMS RPC calls = %d, want 2", got)
	}
}

func TestResolver_ErrorSanitizationAndMissingKey(t *testing.T) {
	mockClient := &mockKMSClient{
		data: map[string]string{
			"prod/app@ACSCurrent": `{"nested":{"a":1}}`,
		},
	}

	res, err := NewResolver(Config{ //nolint:gosec // 测试用模拟 ClientKey 配置
		Endpoint:              "kst-demo.cryptoservice.kms.aliyuncs.com",
		ClientKeyFile:         "/tmp/mock-client-key.json",
		ClientKeyPasswordFile: "/tmp/mock-pass.txt",
		Prefix:                "prod",
	})
	if err != nil {
		t.Fatal(err)
	}
	res.builder = func(_ Config) (secretClient, func(), error) {
		return mockClient, nil, nil
	}

	// SDKError 不得透传原始 Data
	_, err = res.Resolve(context.Background(), "not-exist#key")
	if err == nil {
		t.Fatal("expected error for missing secret")
	}
	if contains := stringContains(err.Error(), "mock-sensitive-raw-response-body"); contains {
		t.Fatalf("SDKError Data leaked in error: %v", err)
	}

	// 非标量 JSON 对象必须报错 ErrSecretKeyNotFound
	_, err = res.Resolve(context.Background(), "app#nested")
	if !errors.Is(err, ErrSecretKeyNotFound) {
		t.Fatalf("expected ErrSecretKeyNotFound for non-scalar json field, got %v", err)
	}
}

func TestNewResolver_Validation(t *testing.T) {
	if _, err := NewResolver(Config{}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("empty config error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewResolver(Config{Endpoint: "ep"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("missing client_key_file error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewResolver(Config{Endpoint: "ep", ClientKeyFile: "/a.json"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("missing password error = %v, want ErrInvalidConfig", err)
	}
}

func stringContains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
