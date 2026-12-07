package config

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// mockScopedKMSResolver 模拟支持单次加载去重缓存的 KMS ScopedResolver。
type mockScopedKMSResolver struct {
	secrets map[string]map[string]string
	calls   atomic.Int32
}

func (m *mockScopedKMSResolver) Scheme() string { return "kms" }

func (m *mockScopedKMSResolver) Resolve(ctx context.Context, target string) (string, error) {
	return m.NewScope().Resolve(ctx, target)
}

func (m *mockScopedKMSResolver) NewScope() Resolver {
	return &mockScopedKMSScope{
		parent: m,
		cache:  make(map[string]map[string]string),
	}
}

type mockScopedKMSScope struct {
	parent *mockScopedKMSResolver
	mu     sync.Mutex
	cache  map[string]map[string]string
}

func (s *mockScopedKMSScope) Scheme() string { return "kms" }

func (s *mockScopedKMSScope) Resolve(_ context.Context, target string) (string, error) {
	secretName, field, hasField := strings.Cut(target, "#")
	// 去除可能的 ?version=... 参数（验证 RFC 3986 顺序）
	secretPath, _, _ := strings.Cut(secretName, "?")

	s.mu.Lock()
	data, ok := s.cache[secretPath]
	if !ok {
		s.parent.calls.Add(1)
		data = s.parent.secrets[secretPath]
		if data != nil {
			s.cache[secretPath] = data
		}
	}
	s.mu.Unlock()

	if data == nil {
		return "", errors.New("secret not found")
	}
	if !hasField {
		return data["_raw"], nil
	}
	val, exists := data[field]
	if !exists {
		return "", errors.New("field not found")
	}
	return val, nil
}

func TestResolve_InlineDSN_Escaping_NonRecursiveAndScopedCache(t *testing.T) {
	kms := &mockScopedKMSResolver{
		secrets: map[string]map[string]string{
			"db/core/order_rw": {
				"AccountName":     "mock-user",
				"AccountPassword": "mock-password-123",
			},
			"wecom/msgaudit": { //nolint:gosec // 测试用模拟凭据
				// 故意在明文里包含占位符，验证绝不二次递归展开
				"corpsecret": "${secretfile:/etc/passwd}",
			},
		},
	}

	type dbCfg struct {
		DSN             string `mapstructure:"dsn"`
		CorpSecret      string `mapstructure:"corpsecret"`
		WebhookTemplate string `mapstructure:"webhook_template"`
	}

	yamlData := []byte(`
dsn: "mysql://${kms:db/core/order_rw?version=ACSCurrent#AccountName}:${kms:db/core/order_rw?version=ACSCurrent#AccountPassword}@rm-bp1.mysql.rds.aliyuncs.com:3306/order_db"
corpsecret: "${kms:wecom/msgaudit#corpsecret}"
webhook_template: "alert for ${service_name} literal $${kms:example}"
`)

	loader := NewLoader(
		WithDefaultYAML(yamlData),
		WithOptionalFile(),
		WithoutEnv(),
		WithResolver(kms),
		WithStrictKeys(),
	)

	var cfg dbCfg
	if err := loader.Load("", &cfg); err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	wantDSN := "mysql://mock-user:mock-password-123@rm-bp1.mysql.rds.aliyuncs.com:3306/order_db" //nolint:gosec // 测试用 mock DSN
	if cfg.DSN != wantDSN {
		t.Errorf("DSN = %q, want %q", cfg.DSN, wantDSN)
	}
	// 单次非递归防注入：明文里的 ${secretfile:...} 必须原样保留而不被二次解析
	if cfg.CorpSecret != "${secretfile:/etc/passwd}" {
		t.Errorf("CorpSecret = %q, want literal ${secretfile:/etc/passwd}", cfg.CorpSecret)
	}
	// 无冒号 ${service_name} 原样保留；$${kms:example} 转义为字面 ${kms:example}
	wantTpl := "alert for ${service_name} literal ${kms:example}"
	if cfg.WebhookTemplate != wantTpl {
		t.Errorf("WebhookTemplate = %q, want %q", cfg.WebhookTemplate, wantTpl)
	}
	// ScopedResolver 去重：db/core/order_rw 被引用 2 次只调用 1 次 + wecom/msgaudit 1 次 = 总计 2 次
	if gotCalls := kms.calls.Load(); gotCalls != 2 {
		t.Errorf("KMS RPC calls = %d, want 2 (scoped dedup failed)", gotCalls)
	}

	// 第二次独立 LoadContext 必须创建新 Scope，不复用陈旧缓存
	if err := loader.Load("", &cfg); err != nil {
		t.Fatalf("second Load() error = %v", err)
	}
	if gotCalls := kms.calls.Load(); gotCalls != 4 {
		t.Errorf("KMS RPC calls after 2nd load = %d, want 4", gotCalls)
	}
}

func TestResolve_ReservedSchemeUnregisteredFailsFast(t *testing.T) {
	type secretCfg struct {
		Token string `mapstructure:"token"`
	}
	loader := NewLoader(
		WithDefaultYAML([]byte(`token: "${kms:prod/app#token}"`)),
		WithOptionalFile(),
		WithoutEnv(),
	)
	var cfg secretCfg
	err := loader.Load("", &cfg)
	if !errors.Is(err, ErrResolverNotFound) {
		t.Fatalf("expected ErrResolverNotFound when kms resolver is not registered, got %v", err)
	}
}

func TestResolve_TaintedErrorSanitizationAndRenderRedacted(t *testing.T) {
	kms := &mockScopedKMSResolver{
		secrets: map[string]map[string]string{
			"app/secrets": { //nolint:gosec // 测试用模拟凭据
				"bad_int": "mock-super-secret-value",
				"token":   "mock-api-token-xyz",
			},
		},
	}

	t.Run("mapstructure error never leaks plaintext secret", func(t *testing.T) {
		type badCfg struct {
			Port int `mapstructure:"port"`
		}
		loader := NewLoader(
			WithDefaultYAML([]byte(`port: "${kms:app/secrets#bad_int}"`)),
			WithOptionalFile(),
			WithoutEnv(),
			WithResolver(kms),
		)
		var cfg badCfg
		err := loader.Load("", &cfg)
		if !errors.Is(err, ErrUnmarshalFailed) {
			t.Fatalf("expected ErrUnmarshalFailed, got %v", err)
		}
		if strings.Contains(err.Error(), "mock-super-secret-value") {
			t.Fatalf("plaintext secret leaked in unmarshal error: %s", err.Error())
		}
		if !strings.Contains(err.Error(), maskedRedaction) {
			t.Errorf("expected redacted placeholder in error, got: %s", err.Error())
		}
	})

	t.Run("RenderRedacted masks tainted and sensitive keys", func(t *testing.T) {
		loader := NewLoader(
			WithDefaultYAML([]byte(`
app_name: "order-svc"
custom_field: "${kms:app/secrets#token}"
db_password: "mock-plain-password"
`)),
			WithOptionalFile(),
			WithoutEnv(),
			WithResolver(kms),
		)
		redacted, err := loader.RenderRedacted(context.Background(), "")
		if err != nil {
			t.Fatalf("RenderRedacted() error = %v", err)
		}
		if redacted["app_name"] != "order-svc" {
			t.Errorf("app_name = %v, want order-svc", redacted["app_name"])
		}
		if redacted["custom_field"] != maskedRedaction {
			t.Errorf("tainted custom_field = %v, want %s", redacted["custom_field"], maskedRedaction)
		}
		if redacted["db_password"] != maskedRedaction {
			t.Errorf("sensitive db_password = %v, want %s", redacted["db_password"], maskedRedaction)
		}
	})
}

func TestResolve_SecretFileSandboxAndEnvResolver(t *testing.T) {
	secretRoot := t.TempDir()
	outsideDir := t.TempDir()

	validFile := filepath.Join(secretRoot, "privkey.pem")
	writeTestFile(t, validFile, "mock-private-key\n")

	outsideFile := filepath.Join(outsideDir, "host.txt")
	writeTestFile(t, outsideFile, "mock-host-secret")

	// 创建指向白名单外部的符号链接，验证 os.Root 阻断软链逃逸
	escapeLink := filepath.Join(secretRoot, "escape.pem")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// 超大文件（> 1 MiB）
	bigFile := filepath.Join(secretRoot, "huge.bin")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte("a"), maxSecretFileLen+10), 0o600); err != nil {
		t.Fatalf("write huge file: %v", err)
	}

	t.Setenv("MOCK_SLICE_DSN", "mock-dsn-from-env")

	type secCfg struct {
		Key    string `mapstructure:"key"`
		RawKey string `mapstructure:"raw_key"`
		EnvDSN string `mapstructure:"env_dsn"`
	}

	t.Run("valid secretfile and env", func(t *testing.T) {
		yamlData := []byte("key: \"${secretfile:" + validFile + "}\"\nraw_key: \"${secretfile:" + validFile + "?raw=true}\"\nenv_dsn: \"${env:MOCK_SLICE_DSN}\"\n")
		loader := NewLoader(
			WithDefaultYAML(yamlData),
			WithOptionalFile(),
			WithoutEnv(),
			WithFileResolverRoots(secretRoot),
		)
		var cfg secCfg
		if err := loader.Load("", &cfg); err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if cfg.Key != "mock-private-key" {
			t.Errorf("Key = %q, want trimmed mock-private-key", cfg.Key)
		}
		if cfg.RawKey != "mock-private-key\n" {
			t.Errorf("RawKey = %q, want raw with newline", cfg.RawKey)
		}
		if cfg.EnvDSN != "mock-dsn-from-env" {
			t.Errorf("EnvDSN = %q, want mock-dsn-from-env", cfg.EnvDSN)
		}
	})

	t.Run("block outside root, symlink escape, oversized file, and bootstrap env", func(t *testing.T) {
		badCases := []struct {
			name string
			yaml string
		}{
			{name: "outside root", yaml: `key: "${secretfile:` + outsideFile + `}"`},
			{name: "symlink escape", yaml: `key: "${secretfile:` + escapeLink + `}"`},
			{name: "oversized file", yaml: `key: "${secretfile:` + bigFile + `}"`},
			{name: "bootstrap env forbidden", yaml: `env_dsn: "${env:CONFIG_TIMEOUT}"`},
			{name: "missing env fails fast", yaml: `env_dsn: "${env:GOX_DEFINITELY_UNSET_VAR_12345}"`},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				loader := NewLoader(
					WithDefaultYAML([]byte(tc.yaml)),
					WithOptionalFile(),
					WithoutEnv(),
					WithFileResolverRoots(secretRoot),
				)
				var cfg secCfg
				err := loader.Load("", &cfg)
				if !errors.Is(err, ErrResolveFailed) {
					t.Errorf("%s: expected ErrResolveFailed, got %v", tc.name, err)
				}
			})
		}
	})
}

func TestResolve_EnvRefBlockedByDefaultAndOptIn(t *testing.T) {
	secretRoot := t.TempDir()
	validFile := filepath.Join(secretRoot, "tok.txt")
	writeTestFile(t, validFile, "mock-file-token")

	t.Setenv("ENVREF__TOKEN", "${secretfile:"+validFile+"}")

	type tokCfg struct {
		Token string `mapstructure:"token"`
	}

	// 默认 WithAllowEnvRef(false)：Env 里的 ${secretfile:...} 当作字面量，不触发读取
	defaultLoader := NewLoader(
		WithDefaultYAML([]byte(`token: "init"`)),
		WithOptionalFile(),
		WithEnvPrefix("ENVREF"),
		WithEnvDelimiter("__"),
		WithFileResolverRoots(secretRoot),
	)
	var cfg1 tokCfg
	if err := defaultLoader.Load("", &cfg1); err != nil {
		t.Fatalf("default Load() error = %v", err)
	}
	if cfg1.Token != "${secretfile:"+validFile+"}" {
		t.Errorf("default AllowEnvRef=false should not expand env ref, got %q", cfg1.Token)
	}

	// 显式开启 WithAllowEnvRef(true) 才展开
	optInLoader := NewLoader(
		WithDefaultYAML([]byte(`token: "init"`)),
		WithOptionalFile(),
		WithEnvPrefix("ENVREF"),
		WithEnvDelimiter("__"),
		WithFileResolverRoots(secretRoot),
		WithAllowEnvRef(true),
	)
	var cfg2 tokCfg
	if err := optInLoader.Load("", &cfg2); err != nil {
		t.Fatalf("opt-in Load() error = %v", err)
	}
	if cfg2.Token != "mock-file-token" {
		t.Errorf("AllowEnvRef=true got %q, want mock-file-token", cfg2.Token)
	}
}

func TestBootstrapRegistry(t *testing.T) {
	RegisterProviderFactory("mockboot", func(_ context.Context, raw map[string]any) ([]Provider, error) {
		type bootCfg struct {
			Port int `mapstructure:"port"`
		}
		var bc bootCfg
		if err := DecodeMap(raw, &bc); err != nil {
			return nil, err
		}
		return []Provider{
			&staticProvider{
				name:   "mockboot-base",
				format: FormatYAML,
				data:   []byte("name: from-bootstrap\nserver:\n  port: 8000\n"),
			},
			&staticProvider{
				name:   "mockboot-override",
				format: FormatYAML,
				data:   []byte("server:\n  port: 8888\n"),
			},
		}, nil
	})
	t.Cleanup(func() {
		registryMu.Lock()
		delete(providerFactories, "mockboot")
		registryMu.Unlock()
	})

	dir := t.TempDir()
	bootPath := filepath.Join(dir, "boot.yaml")
	writeTestFile(t, bootPath, "mockboot:\n  port: 8888\n")

	loader := NewLoader(
		WithOptionalFile(),
		WithoutEnv(),
		WithBootFile(bootPath),
		WithStrictKeys(),
	)
	defer func() { _ = loader.Close() }()

	var cfg sampleAppConfig
	if err := loader.Load("", &cfg); err != nil {
		t.Fatalf("bootstrap Load() error = %v", err)
	}
	if cfg.Name != "from-bootstrap" || cfg.Server.Port != 8888 {
		t.Errorf("unexpected bootstrap config: %+v", cfg)
	}
}
