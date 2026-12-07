package alikms

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	kms20160120 "github.com/alibabacloud-go/kms-20160120/v3/client"
	"github.com/alibabacloud-go/tea/tea"
	"github.com/chinayin/gox/config"
)

type mockKMSClient struct {
	data   map[string]string // key = secretName + "@" + stage
	err    error
	delay  time.Duration
	empty  bool
	calls  atomic.Int32
	closed atomic.Int32
}

func (m *mockKMSClient) GetSecretValue(req *kms20160120.GetSecretValueRequest) (*kms20160120.GetSecretValueResponse, error) {
	m.calls.Add(1)
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	if m.err != nil {
		return nil, m.err
	}
	if m.empty {
		return &kms20160120.GetSecretValueResponse{Body: &kms20160120.GetSecretValueResponseBody{}}, nil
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
		RegionID:          "cn-hangzhou",
		Endpoint:          "https://kst-demo.cryptoservice.kms.aliyuncs.com/",
		ClientKeyFile:     "/tmp/mock-client-key.json",
		ClientKeyPassword: "mock-client-key-password",
		Prefix:            "prod",
	})
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	if res.cfg.Endpoint != "kst-demo.cryptoservice.kms.aliyuncs.com" {
		t.Errorf("normalized Endpoint = %q", res.cfg.Endpoint)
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
		RegionID:              "cn-hangzhou",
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
	if strings.Contains(err.Error(), "mock-sensitive-raw-response-body") {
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
	if _, err := NewResolver(Config{Endpoint: "ep", ClientKeyFile: "/a.json", ClientKeyPassword: "mock-password"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("missing region_id without ca_file error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewResolver(Config{RegionID: "cn-hangzhou", Endpoint: "ep"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("missing client_key_file error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewResolver(Config{RegionID: "cn-hangzhou", Endpoint: "ep", ClientKeyFile: "/a.json"}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("missing password error = %v, want ErrInvalidConfig", err)
	}
}

func TestWriteTempPasswordFile_PermissionsAndCleanup(t *testing.T) {
	path, err := writeTempPasswordFile("mock-temp-password")
	if err != nil {
		t.Fatalf("writeTempPasswordFile() error = %v", err)
	}
	defer func() { _ = os.Remove(path) }()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("os.Stat() error = %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("temp password file perm = %o, want 0600", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "mock-temp-password" {
		t.Errorf("temp password content = (%q, %v)", string(raw), err)
	}
}

func TestBootFileFactory_ValidAndInvalid(t *testing.T) {
	t.Run("boot.yaml kms section missing required fields fails fast", func(t *testing.T) {
		dir := t.TempDir()
		bootPath := filepath.Join(dir, "boot.yaml")
		if err := os.WriteFile(bootPath, []byte("kms:\n  region_id: cn-beijing\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		loader := config.NewLoader(
			config.WithOptionalFile(),
			config.WithoutEnv(),
			config.WithBootFile(bootPath),
		)
		var out struct{}
		if err := loader.LoadContext(context.Background(), "", &out); err == nil {
			t.Fatal("expected fail-fast error when boot.yaml kms section lacks client_key_file")
		}
	})

	t.Run("boot.yaml kms section initializes resolver via WithBootFile and cleans up on Close", func(t *testing.T) {
		dir := t.TempDir()
		bootPath := filepath.Join(dir, "boot.yaml")
		content := "kms:\n  region_id: cn-beijing\n  endpoint: https://kst-mock.cryptoservice.kms.aliyuncs.com/\n  client_key_file: /tmp/mock-key.json\n  client_key_password: \"${env:TEST_BOOT_KMS_PASS}\"\n  prefix: /aws-us-dev/\n"
		if err := os.WriteFile(bootPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TEST_BOOT_KMS_PASS", "mock-kms-boot-pass")

		loader := config.NewLoader(
			config.WithDefaultYAML([]byte("app: demo\n")),
			config.WithOptionalFile(),
			config.WithoutEnv(),
			config.WithBootFile(bootPath),
		)
		type simpleCfg struct {
			App string `mapstructure:"app"`
		}
		var cfg simpleCfg
		if err := loader.LoadContext(context.Background(), "", &cfg); err != nil {
			t.Fatalf("LoadContext(WithBootFile) error = %v", err)
		}
		if cfg.App != "demo" {
			t.Errorf("App = %q, want demo", cfg.App)
		}
		if err := loader.Close(); err != nil {
			t.Errorf("Loader.Close() error = %v", err)
		}
	})
}

func TestBuildRegionInfo_AllModes(t *testing.T) {
	withCA := buildRegionInfo(Config{RegionID: "cn-beijing", Endpoint: "kst-mock.cryptoservice.kms.aliyuncs.com", CAFile: "/tmp/ca.pem"})
	if withCA.CaFilePath != "/tmp/ca.pem" || withCA.Endpoint != "kst-mock.cryptoservice.kms.aliyuncs.com" {
		t.Errorf("unexpected CA RegionInfo: %+v", withCA)
	}

	withEP := buildRegionInfo(Config{RegionID: "cn-beijing", Endpoint: "kst-mock.cryptoservice.kms.aliyuncs.com"})
	if !withEP.Vpc || withEP.Endpoint != "kst-mock.cryptoservice.kms.aliyuncs.com" {
		t.Errorf("unexpected VPC Endpoint RegionInfo: %+v", withEP)
	}

	withRegion := buildRegionInfo(Config{RegionID: "cn-hangzhou"})
	if withRegion.RegionId != "cn-hangzhou" || withRegion.Endpoint != "" {
		t.Errorf("unexpected RegionID-only RegionInfo: %+v", withRegion)
	}
}

func TestDefaultSecretClientBuilder_RealSDKInitAndCleanup(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "mock-client-key.json")
	if err := os.WriteFile(keyPath, []byte(`{"KeyId":"mock-key-id","PrivateKeyData":"mock-p12-base64"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	caPath := filepath.Join(dir, "mock-ca.pem")
	if err := os.WriteFile(caPath, []byte("-----BEGIN CERTIFICATE-----\nMOCK\n-----END CERTIFICATE-----\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("real SDK Init with built-in CA and temp password cleanup", func(t *testing.T) {
		client, cleanup, err := defaultSecretClientBuilder(Config{ //nolint:gosec // 测试用模拟凭据
			RegionID:          "cn-beijing",
			Endpoint:          "kst-mock.cryptoservice.kms.aliyuncs.com",
			ClientKeyFile:     keyPath,
			ClientKeyPassword: "mock-temp-password",
		})
		if err != nil {
			t.Fatalf("defaultSecretClientBuilder() error = %v", err)
		}
		if cleanup == nil {
			t.Fatal("expected non-nil cleanup func for inline password")
		}
		if err := client.Close(); err != nil {
			t.Errorf("client.Close() error = %v", err)
		}
		cleanup()
	})

	t.Run("real SDK Init with explicit CAFile and password file", func(t *testing.T) {
		passPath := filepath.Join(dir, "mock-pass.txt")
		if err := os.WriteFile(passPath, []byte("mock-file-password"), 0o600); err != nil {
			t.Fatal(err)
		}
		client, cleanup, err := defaultSecretClientBuilder(Config{
			RegionID:              "cn-beijing",
			Endpoint:              "kst-mock.cryptoservice.kms.aliyuncs.com",
			CAFile:                caPath,
			ClientKeyFile:         keyPath,
			ClientKeyPasswordFile: passPath,
		})
		if err != nil {
			t.Fatalf("defaultSecretClientBuilder(CAFile) error = %v", err)
		}
		if cleanup != nil {
			t.Error("expected nil cleanup when using ClientKeyPasswordFile")
		}
		_ = client.Close()
	})

	t.Run("real SDK Init fails when client_key_file missing", func(t *testing.T) {
		_, _, err := defaultSecretClientBuilder(Config{ //nolint:gosec // 测试用模拟凭据
			RegionID:          "cn-beijing",
			Endpoint:          "kst-mock.cryptoservice.kms.aliyuncs.com",
			ClientKeyFile:     filepath.Join(dir, "missing.json"),
			ClientKeyPassword: "mock-temp-password",
		})
		if err == nil {
			t.Fatal("expected Init() error for missing ClientKeyFile")
		}
	})
}

func TestResolver_LifecycleTimeoutAndEdgeCases(t *testing.T) {
	mockClient := &mockKMSClient{
		data: map[string]string{
			"dev/plain@ACSCurrent":   "mock-raw-secret-token",
			"dev/scalars@ACSCurrent": `{"enabled":true,"null_val":null}`,
			"dev/badjson@ACSCurrent": "not-json",
		},
	}

	var cleaned atomic.Int32
	res, err := NewResolver(Config{
		RegionID:          "cn-beijing",
		Endpoint:          "kst-mock.cryptoservice.kms.aliyuncs.com",
		ClientKeyFile:     "/tmp/mock-key.json",
		ClientKeyPassword: "mock-password",
		Prefix:            "dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	res.builder = func(_ Config) (secretClient, func(), error) {
		return mockClient, func() { cleaned.Add(1) }, nil
	}

	// 验证 scopedResolver.Scheme 与标量提取（纯文本 / bool / null / 非法 JSON）
	scope := res.NewScope()
	if scope.Scheme() != "kms" {
		t.Errorf("scoped Scheme() = %q, want kms", scope.Scheme())
	}
	if v, err := scope.Resolve(context.Background(), "plain"); err != nil || v != "mock-raw-secret-token" {
		t.Errorf("plain resolve = (%q, %v)", v, err)
	}
	if v, err := scope.Resolve(context.Background(), "scalars#enabled"); err != nil || v != "true" {
		t.Errorf("bool resolve = (%q, %v)", v, err)
	}
	if _, err := scope.Resolve(context.Background(), "scalars#null_val"); !errors.Is(err, ErrSecretKeyNotFound) {
		t.Errorf("null key error = %v, want ErrSecretKeyNotFound", err)
	}
	if _, err := scope.Resolve(context.Background(), "badjson#key"); !errors.Is(err, ErrSecretKeyNotFound) {
		t.Errorf("bad json error = %v, want ErrSecretKeyNotFound", err)
	}

	// 验证单次作用域并发 singleflight 去重
	slowClient := &mockKMSClient{
		data:  map[string]string{"dev/shared@ACSCurrent": `{"pw":"mock-concurrent-pw"}`},
		delay: 20 * time.Millisecond,
	}
	resConcurrent, err := NewResolver(Config{
		RegionID:          "cn-beijing",
		Endpoint:          "kst-mock.cryptoservice.kms.aliyuncs.com",
		ClientKeyFile:     "/tmp/mock-key.json",
		ClientKeyPassword: "mock-password",
		Prefix:            "dev",
	})
	if err != nil {
		t.Fatal(err)
	}
	resConcurrent.builder = func(_ Config) (secretClient, func(), error) { return slowClient, nil, nil }
	sharedScope := resConcurrent.NewScope()

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			got, resolveErr := sharedScope.Resolve(context.Background(), "shared#pw")
			if resolveErr != nil || got != "mock-concurrent-pw" {
				t.Errorf("concurrent Resolve() = (%q, %v)", got, resolveErr)
			}
		})
	}
	wg.Wait()
	if calls := slowClient.calls.Load(); calls != 1 {
		t.Errorf("singleflight calls = %d, want 1", calls)
	}

	// 验证 ctx 超时立即返回
	timeoutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
	defer cancel()
	if _, err := resConcurrent.Resolve(timeoutCtx, "shared#pw"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout error = %v, want DeadlineExceeded", err)
	}

	// 验证空 SecretData 与普通错误包装
	emptyRes, _ := NewResolver(Config{
		RegionID: "cn-beijing", Endpoint: "kst-mock.cryptoservice.kms.aliyuncs.com",
		ClientKeyFile: "/tmp/mock.json", ClientKeyPassword: "mock-password",
	})
	emptyRes.builder = func(_ Config) (secretClient, func(), error) { return &mockKMSClient{empty: true}, nil, nil }
	if _, err := emptyRes.Resolve(context.Background(), "any"); err == nil {
		t.Error("expected error for empty SecretData")
	}

	errRes, _ := NewResolver(Config{
		RegionID: "cn-beijing", Endpoint: "kst-mock.cryptoservice.kms.aliyuncs.com",
		ClientKeyFile: "/tmp/mock.json", ClientKeyPassword: "mock-password",
	})
	errRes.builder = func(_ Config) (secretClient, func(), error) {
		return &mockKMSClient{err: errors.New("network dial timeout")}, nil, nil
	}
	if _, err := errRes.Resolve(context.Background(), "any"); err == nil || !strings.Contains(err.Error(), "network dial timeout") {
		t.Errorf("non-SDK error = %v", err)
	}

	// 验证 Close 幂等与 Close 后拒绝调用
	if err := res.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := res.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if mockClient.closed.Load() != 1 || cleaned.Load() != 1 {
		t.Errorf("close/cleanup counts = (%d, %d), want (1, 1)", mockClient.closed.Load(), cleaned.Load())
	}
	if _, err := res.Resolve(context.Background(), "plain"); err == nil {
		t.Error("expected error after Close()")
	}
}
