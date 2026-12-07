package config

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type sampleServerConfig struct {
	Host         string            `mapstructure:"host"`
	Port         int               `mapstructure:"port"`
	Enabled      bool              `mapstructure:"enabled"`
	ReadTimeout  time.Duration     `mapstructure:"read_timeout"`
	ListenAddr   netip.Addr        `mapstructure:"listen_addr"`
	MaxIdleConns uint              `mapstructure:"max_idle_conns"`
	Tags         []string          `mapstructure:"tags"`
	Headers      map[string]string `mapstructure:"headers"`
}

type sampleAppConfig struct {
	Name   string             `mapstructure:"name"`
	Server sampleServerConfig `mapstructure:"server"`
}

func (c *sampleAppConfig) Validate() error {
	if c.Server.Port < 0 || c.Server.Port > 65535 {
		return fmt.Errorf("invalid port: %d", c.Server.Port)
	}
	return nil
}

type staticProvider struct {
	name   string
	format Format
	data   []byte
	err    error
	delay  time.Duration
}

func (p *staticProvider) Name() string   { return p.name }
func (p *staticProvider) Format() Format { return p.format }
func (p *staticProvider) Load(ctx context.Context) ([]byte, error) {
	if p.delay > 0 {
		select {
		case <-time.After(p.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if p.err != nil {
		return nil, p.err
	}
	return p.data, nil
}

func TestLoader_LayerPriorityAndCasePreservation(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "server.yaml")
	overlayPath := filepath.Join(dir, "server.prod.yaml")
	localPath := filepath.Join(dir, "server.local.yaml")

	defaultYAML := []byte(`
name: default-app
server:
  host: "0.0.0.0"
  port: 8080
  enabled: true
  read_timeout: "5s"
  max_idle_conns: 10
  tags: ["a", "b"]
  headers:
    X-Api-Key: "default-val"
    X-Keep-Me: "stay"
`)
	writeTestFile(t, basePath, `
name: base-app
server:
  port: 8081
  headers:
    X-Api-Key: "base-val"
`)
	writeTestFile(t, overlayPath, `
server:
  port: 8082
  tags: ["prod-only"]
`)
	writeTestFile(t, localPath, `
server:
  port: 8084
`)

	remote := &staticProvider{
		name:   "mock-nacos",
		format: FormatYAML,
		data: []byte(`
server:
  port: 8083
  read_timeout: "15s"
  listen_addr: "127.0.0.1"
`),
	}

	t.Setenv("MYAPP__SERVER__PORT", "9090")
	t.Setenv("MYAPP__SERVER__MAX_IDLE_CONNS", "32")
	t.Setenv("CONFIG_TIMEOUT", "30s") // 引导变量绝不能污染业务配置

	loader := NewLoader(
		WithDefaultYAML(defaultYAML),
		WithOverlayFiles(overlayPath),
		WithProvider(remote),
		WithEnvPrefix("MYAPP"),
		WithEnvDelimiter("__"),
		WithStrictKeys(),
	)

	var cfg sampleAppConfig
	if err := loader.Load(basePath, &cfg); err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Name != "base-app" {
		t.Errorf("Name = %q, want base-app", cfg.Name)
	}
	if cfg.Server.Port != 9090 {
		t.Errorf("Port = %d, want 9090 (env highest priority)", cfg.Server.Port)
	}
	if cfg.Server.MaxIdleConns != 32 {
		t.Errorf("MaxIdleConns = %d, want 32", cfg.Server.MaxIdleConns)
	}
	if cfg.Server.ReadTimeout != 15*time.Second {
		t.Errorf("ReadTimeout = %v, want 15s", cfg.Server.ReadTimeout)
	}
	if cfg.Server.ListenAddr != netip.MustParseAddr("127.0.0.1") {
		t.Errorf("ListenAddr = %v, want 127.0.0.1", cfg.Server.ListenAddr)
	}
	// slice 整表替换
	if len(cfg.Server.Tags) != 1 || cfg.Server.Tags[0] != "prod-only" {
		t.Errorf("Tags = %v, want [prod-only]", cfg.Server.Tags)
	}
	// 动态 map 大小写保真 + 深合并
	if cfg.Server.Headers["X-Api-Key"] != "base-val" || cfg.Server.Headers["X-Keep-Me"] != "stay" {
		t.Errorf("Headers = %#v, want case-preserved deep merged map", cfg.Server.Headers)
	}
}

func TestLoader_ZeroValueAndNilMapProtection(t *testing.T) {
	dir := t.TempDir()
	basePath := filepath.Join(dir, "app.yaml")
	localPath := filepath.Join(dir, "app.local.yaml")

	// 默认非零值
	defaultYAML := []byte(`
name: "non-empty"
server:
  host: "127.0.0.1"
  port: 8080
  enabled: true
`)
	// base 中写空 server:（解析为 nil）不得抹平默认层 server 子树
	writeTestFile(t, basePath, `
server:
`)
	// local 显式覆盖为零值 0 / false / ""
	writeTestFile(t, localPath, `
name: ""
server:
  port: 0
  enabled: false
`)

	loader := NewLoader(WithDefaultYAML(defaultYAML), WithoutEnv(), WithStrictKeys())

	// 故意传入非零脏结构体，验证 ZeroFields=true 清零残留
	cfg := sampleAppConfig{
		Name: "dirty",
		Server: sampleServerConfig{
			Port: 9999,
			Tags: []string{"stale"},
		},
	}
	if err := loader.Load(basePath, &cfg); err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Name != "" {
		t.Errorf("Name = %q, want empty string", cfg.Name)
	}
	if cfg.Server.Host != "127.0.0.1" {
		t.Errorf("Host = %q, want 127.0.0.1 (nil map must not wipe defaults)", cfg.Server.Host)
	}
	if cfg.Server.Port != 0 {
		t.Errorf("Port = %d, want 0", cfg.Server.Port)
	}
	if cfg.Server.Enabled {
		t.Error("Enabled = true, want false")
	}
	if len(cfg.Server.Tags) != 0 {
		t.Errorf("Tags = %v, want empty (ZeroFields must clear stale slice)", cfg.Server.Tags)
	}
}

func TestLoader_StrictDecodingRejectsWeakTypeTraps(t *testing.T) {
	t.Run("reject negative into uint", func(t *testing.T) {
		loader := NewLoader(
			WithDefaultYAML([]byte("server:\n  max_idle_conns: -1\n")),
			WithOptionalFile(),
			WithoutEnv(),
		)
		var cfg sampleAppConfig
		err := loader.Load("", &cfg)
		if !errors.Is(err, ErrUnmarshalFailed) {
			t.Fatalf("expected ErrUnmarshalFailed for negative uint, got %v", err)
		}
	})

	t.Run("reject empty string into int and duration", func(t *testing.T) {
		t.Setenv("STRICTAPP__SERVER__PORT", "")
		loader := NewLoader(
			WithDefaultYAML([]byte("server:\n  port: 8080\n")),
			WithOptionalFile(),
			WithEnvPrefix("STRICTAPP"),
			WithEnvDelimiter("__"),
		)
		var cfg sampleAppConfig
		err := loader.Load("", &cfg)
		if !errors.Is(err, ErrUnmarshalFailed) {
			t.Fatalf("expected ErrUnmarshalFailed for empty string int, got %v", err)
		}
	})

	t.Run("reject unknown key with WithStrictKeys", func(t *testing.T) {
		loader := NewLoader(
			WithDefaultYAML([]byte("server:\n  port: 8080\n  port_typo: 9999\n")),
			WithOptionalFile(),
			WithoutEnv(),
			WithStrictKeys(),
		)
		var cfg sampleAppConfig
		err := loader.Load("", &cfg)
		if !errors.Is(err, ErrUnmarshalFailed) {
			t.Fatalf("expected ErrUnmarshalFailed for unknown key, got %v", err)
		}
	})

	t.Run("reject invalid target", func(t *testing.T) {
		loader := NewLoader(WithOptionalFile(), WithoutEnv())
		if err := loader.Load("", nil); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("nil target error = %v, want ErrInvalidTarget", err)
		}
		var cfg sampleAppConfig
		if err := loader.Load("", cfg); !errors.Is(err, ErrInvalidTarget) {
			t.Errorf("non-pointer target error = %v, want ErrInvalidTarget", err)
		}
	})
}

func TestLoader_NoPrefixEnvOnlyOverridesKnownLeavesAndNeverLeaksHostEnv(t *testing.T) {
	t.Setenv("SERVER_PORT", "7070")
	t.Setenv("GOX_RANDOM_UNRELATED_HOST_VAR", "should-not-appear")
	t.Setenv("CONFIG_TIMEOUT", "12s")

	loader := NewLoader(
		WithDefaultYAML([]byte("name: demo\nserver:\n  port: 8080\n")),
		WithOptionalFile(),
		WithStrictKeys(),
	)

	rendered, err := loader.Render(context.Background(), "")
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if _, leaked := rendered["gox_random_unrelated_host_var"]; leaked {
		t.Errorf("unrelated host env leaked into Render(): %#v", rendered)
	}
	if _, leaked := rendered["path"]; leaked {
		t.Errorf("PATH leaked into Render(): %#v", rendered)
	}

	var cfg sampleAppConfig
	if err := loader.Load("", &cfg); err != nil {
		t.Fatalf("Load() with WithStrictKeys() and no-prefix env should succeed, got: %v", err)
	}
	if cfg.Server.Port != 7070 {
		t.Errorf("Port = %d, want 7070", cfg.Server.Port)
	}
}

func TestLoader_JSONBigIntPreservation(t *testing.T) {
	type idCfg struct {
		SnowflakeID int64 `mapstructure:"snowflake_id"`
	}
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "id.json")
	// 超过 float64 53 位精度上限的 int64
	writeTestFile(t, jsonPath, `{"snowflake_id": 1234567890123456789}`)

	loader := NewLoader(WithoutEnv(), WithStrictKeys())
	var cfg idCfg
	if err := loader.Load(jsonPath, &cfg); err != nil {
		t.Fatalf("Load(json) error = %v", err)
	}
	if cfg.SnowflakeID != 1234567890123456789 {
		t.Errorf("SnowflakeID = %d, want 1234567890123456789", cfg.SnowflakeID)
	}
}

func TestLoader_ConcurrentStatelessIsolation(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "a.yaml")
	f2 := filepath.Join(dir, "b.yaml")
	writeTestFile(t, f1, "name: svc-a\nserver:\n  port: 8001\n")
	writeTestFile(t, f2, "name: svc-b\nserver:\n  port: 8002\n")

	loader := NewLoader(WithoutEnv(), WithStrictKeys())

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			var cfg sampleAppConfig
			if idx%2 == 0 {
				if err := loader.Load(f1, &cfg); err != nil {
					t.Errorf("Load(f1) error = %v", err)
					return
				}
				if cfg.Name != "svc-a" || cfg.Server.Port != 8001 {
					t.Errorf("cross-contamination on f1: %+v", cfg)
				}
			} else {
				if err := loader.Load(f2, &cfg); err != nil {
					t.Errorf("Load(f2) error = %v", err)
					return
				}
				if cfg.Name != "svc-b" || cfg.Server.Port != 8002 {
					t.Errorf("cross-contamination on f2: %+v", cfg)
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestLoadDirectory_GenericAndErrorChain(t *testing.T) {
	t.Run("loads multiple files and skips local files", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "a.yaml"), "name: a\nserver:\n  port: 8001\n")
		writeTestFile(t, filepath.Join(dir, "a.local.yaml"), "server:\n  port: 9001\n")
		writeTestFile(t, filepath.Join(dir, "b.yml"), "name: b\nserver:\n  port: 8002\n")
		writeTestFile(t, filepath.Join(dir, "B.LOCAL.YML"), "server:\n  port: 9999\n")

		loader := NewLoader(WithoutEnv())
		cfgs, err := LoadDirectory[sampleAppConfig](context.Background(), loader, dir)
		if err != nil {
			t.Fatalf("LoadDirectory() error = %v", err)
		}
		if len(cfgs) != 2 {
			t.Fatalf("got %d configs, want 2", len(cfgs))
		}
		if cfgs[0].Server.Port != 9001 {
			t.Errorf("a.yaml local override not applied: port=%d", cfgs[0].Server.Port)
		}
	})

	t.Run("validation error is NOT wrapped as ErrReadFailed", func(t *testing.T) {
		dir := t.TempDir()
		writeTestFile(t, filepath.Join(dir, "bad.yaml"), "name: bad\nserver:\n  port: 70000\n")

		_, err := LoadDirectory[sampleAppConfig](context.Background(), NewLoader(WithoutEnv()), dir)
		if !errors.Is(err, ErrValidationFailed) {
			t.Fatalf("expected ErrValidationFailed, got %v", err)
		}
		if errors.Is(err, ErrReadFailed) {
			t.Errorf("validation failure must not match ErrReadFailed: %v", err)
		}
	})

	t.Run("empty dir returns ErrNotFound", func(t *testing.T) {
		_, err := LoadDirectory[sampleAppConfig](context.Background(), NewLoader(WithoutEnv()), t.TempDir())
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("expected ErrNotFound, got %v", err)
		}
	})
}

func TestLoader_ProviderTimeout(t *testing.T) {
	slow := &staticProvider{
		name:  "slow-remote",
		delay: 500 * time.Millisecond,
		data:  []byte("name: late\n"),
	}
	loader := NewLoader(
		WithOptionalFile(),
		WithoutEnv(),
		WithProvider(slow),
		WithTimeout(30*time.Millisecond),
	)
	var cfg sampleAppConfig
	err := loader.Load("", &cfg)
	if !errors.Is(err, ErrReadFailed) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected ErrReadFailed wrapping DeadlineExceeded, got %v", err)
	}
}

func TestLoader_DottedMapKeysPreserved(t *testing.T) {
	type loggerCfg struct {
		Levels map[string]string `mapstructure:"levels"`
	}
	loader := NewLoader(
		WithDefaultYAML([]byte("levels:\n  \"github.com/gin-gonic\": \"warn\"\n")),
		WithOptionalFile(),
		WithoutEnv(),
	)
	var cfg loggerCfg
	if err := loader.Load("", &cfg); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Levels["github.com/gin-gonic"] != "warn" {
		t.Errorf("dotted map key corrupted: %#v", cfg.Levels)
	}
}

func TestLoader_JSONFile_WithoutLocalFile_AndTagName(t *testing.T) {
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "app.json")
	localPath := filepath.Join(dir, "app.local.json")
	writeTestFile(t, mainPath, `{"app_name":"json-svc","port":8088,"big_id":9223372036854775800,"ratio":1.5,"enabled":true,"max_uint":42}`)
	writeTestFile(t, localPath, `{"port":9999}`)

	type jsonTaggedCfg struct {
		AppName string  `json:"app_name"`
		Port    int     `json:"port"`
		BigID   int64   `json:"big_id"`
		Ratio   float64 `json:"ratio"`
		Enabled bool    `json:"enabled"`
		MaxUint uint64  `json:"max_uint"`
	}

	loader := NewLoader(
		WithoutEnv(),
		WithoutLocalFile(),
		WithTagName("json"),
		WithStrictKeys(),
	)
	var cfg jsonTaggedCfg
	if err := loader.Load(mainPath, &cfg); err != nil {
		t.Fatalf("Load(json) error = %v", err)
	}
	if cfg.AppName != "json-svc" || cfg.Port != 8088 || cfg.BigID != 9223372036854775800 || cfg.Ratio != 1.5 || !cfg.Enabled || cfg.MaxUint != 42 {
		t.Errorf("unexpected json config: %+v", cfg)
	}
}

type closableResolver struct {
	scheme string
	values map[string]string
	closed *int
}

func (r closableResolver) Scheme() string { return r.scheme }

func (r closableResolver) Resolve(_ context.Context, target string) (string, error) {
	return r.values[target], nil
}

func (r closableResolver) Close() error {
	if r.closed != nil {
		*r.closed++
	}
	return nil
}

func TestLoader_WithBootFile_FullLifecycle(t *testing.T) {
	var closedCount int
	RegisterResolverFactory("testboot", func(_ context.Context, raw map[string]any) (Resolver, error) {
		type bootPluginCfg struct {
			Prefix string `mapstructure:"prefix"`
			Token  string `mapstructure:"token"`
		}
		var pc bootPluginCfg
		if err := DecodeMap(raw, &pc); err != nil {
			return nil, err
		}
		return closableResolver{
			scheme: "testboot",
			values: map[string]string{"k": pc.Prefix + ":" + pc.Token},
			closed: &closedCount,
		}, nil
	})
	t.Cleanup(func() {
		registryMu.Lock()
		delete(resolverFactories, "testboot")
		registryMu.Unlock()
	})

	t.Run("missing boot.yaml skips silently", func(t *testing.T) {
		loader := NewLoader(
			WithDefaultYAML([]byte("name: local-only\n")),
			WithOptionalFile(),
			WithoutEnv(),
			WithBootFile(filepath.Join(t.TempDir(), "not-exist-boot.yaml")),
		)
		var cfg sampleAppConfig
		if err := loader.Load("", &cfg); err != nil {
			t.Fatalf("missing boot file should skip silently, got %v", err)
		}
		if cfg.Name != "local-only" {
			t.Errorf("Name = %q, want local-only", cfg.Name)
		}
	})

	t.Run("boot.yaml + boot.local.yaml + env placeholder + env override + Close", func(t *testing.T) {
		dir := t.TempDir()
		bootPath := filepath.Join(dir, "boot.yaml")
		bootLocalPath := filepath.Join(dir, "boot.local.yaml")
		writeTestFile(t, bootPath, "testboot:\n  prefix: dev\n  token: \"${env:TEST_BOOT_TOKEN}\"\n")
		writeTestFile(t, bootLocalPath, "testboot:\n  prefix: uat\n")

		t.Setenv("TEST_BOOT_TOKEN", "mock-secret-tok")
		t.Setenv("APP_TESTBOOT_PREFIX", "prod")

		type bootCfg struct {
			Secret string `mapstructure:"secret"`
		}
		loader := NewLoader(
			WithDefaultYAML([]byte("secret: \"${testboot:k}\"\n")),
			WithOptionalFile(),
			WithEnvPrefix("APP"),
			WithBootFile(bootPath),
		)
		var cfg bootCfg
		if err := loader.LoadContext(context.Background(), "", &cfg); err != nil {
			t.Fatalf("LoadContext(WithBootFile) error = %v", err)
		}
		if cfg.Secret != "prod:mock-secret-tok" {
			t.Errorf("Secret = %q, want prod:mock-secret-tok", cfg.Secret)
		}

		// 验证 Close 幂等且关闭后拒绝再次加载
		if err := loader.Close(); err != nil {
			t.Fatalf("first Close() error = %v", err)
		}
		if err := loader.Close(); err != nil {
			t.Fatalf("second Close() error = %v", err)
		}
		if closedCount != 1 {
			t.Errorf("resolver Close() count = %d, want 1", closedCount)
		}
		if err := loader.LoadContext(context.Background(), "", &cfg); err == nil {
			t.Error("expected error when loading after Close()")
		}
	})

	t.Run("boot.local.yaml enabled false skips section", func(t *testing.T) {
		dir := t.TempDir()
		bootPath := filepath.Join(dir, "boot.yaml")
		bootLocalPath := filepath.Join(dir, "boot.local.yaml")
		writeTestFile(t, bootPath, "unknown_disabled:\n  foo: bar\n")
		writeTestFile(t, bootLocalPath, "unknown_disabled:\n  enabled: false\n")

		loader := NewLoader(
			WithDefaultYAML([]byte("name: disabled-ok\n")),
			WithOptionalFile(),
			WithoutEnv(),
			WithBootFile(bootPath),
		)
		var cfg sampleAppConfig
		if err := loader.Load("", &cfg); err != nil {
			t.Fatalf("disabled section should be skipped, got %v", err)
		}
		if cfg.Name != "disabled-ok" {
			t.Errorf("Name = %q, want disabled-ok", cfg.Name)
		}
	})

	t.Run("unknown active boot section fails fast", func(t *testing.T) {
		dir := t.TempDir()
		bootPath := filepath.Join(dir, "boot.yaml")
		writeTestFile(t, bootPath, "unregistered_driver:\n  addr: 127.0.0.1\n")

		loader := NewLoader(WithOptionalFile(), WithoutEnv(), WithBootFile(bootPath))
		var cfg sampleAppConfig
		if err := loader.Load("", &cfg); !errors.Is(err, ErrProviderNotFound) {
			t.Fatalf("expected ErrProviderNotFound for unknown boot section, got %v", err)
		}
	})
}

func TestLoader_RenderRedacted_NestedSlicesAndMaps(t *testing.T) {
	t.Setenv("NESTED_API_KEY", "mock-nested-secret")
	yamlData := []byte(`
items:
  - name: public-node
    api_token: "mock-plain-token"
    endpoint: "https://svc?key=${env:NESTED_API_KEY}"
  - "prefix-${env:NESTED_API_KEY}"
`)
	loader := NewLoader(
		WithDefaultYAML(yamlData),
		WithOptionalFile(),
		WithoutEnv(),
	)
	rendered, err := loader.Render(context.Background(), "")
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if len(rendered) != 1 {
		t.Fatalf("Render() len = %d, want 1", len(rendered))
	}

	redacted, err := loader.RenderRedacted(context.Background(), "")
	if err != nil {
		t.Fatalf("RenderRedacted() error = %v", err)
	}
	items, ok := redacted["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("redacted items = %#v", redacted["items"])
	}
	first, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("items[0] = %#v", items[0])
	}
	if first["name"] != "public-node" || first["api_token"] != "******" || first["endpoint"] != "******" {
		t.Errorf("unexpected redacted map in slice: %#v", first)
	}
	if items[1] != "******" {
		t.Errorf("redacted slice element = %#v, want ******", items[1])
	}
}

func BenchmarkLoader_Load(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "server.yaml")
	content := `
name: bench-svc
server:
  host: "0.0.0.0"
  port: 8080
  enabled: true
  read_timeout: "10s"
  max_idle_conns: 16
  tags: ["api", "v1"]
  headers:
    X-Service: "bench"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		b.Fatal(err)
	}

	loader := NewLoader(WithoutEnv(), WithStrictKeys())
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		var cfg sampleAppConfig
		if err := loader.Load(path, &cfg); err != nil {
			b.Fatal(err)
		}
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
