package nacos

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinayin/gox/config"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

type mockFetcher struct {
	content string
	err     error
	delay   time.Duration
	closed  atomic.Int32
	lastReq vo.ConfigParam
}

func (m *mockFetcher) GetConfig(param vo.ConfigParam) (string, error) {
	m.lastReq = param
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	return m.content, m.err
}

func (m *mockFetcher) CloseClient() {
	m.closed.Add(1)
}

func TestNewProvider_Validation(t *testing.T) {
	if _, err := NewProvider(Config{DataID: "app.yaml"}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("missing addrs/endpoint error = %v, want ErrInvalidConfig", err)
	}
	if _, err := NewProvider(Config{Addrs: []string{"127.0.0.1:8848"}}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("missing data_id error = %v, want ErrInvalidConfig", err)
	}

	p, err := NewProvider(Config{
		Addrs:  []string{"127.0.0.1:8848"},
		DataID: "server.yaml",
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	if p.cfg.Group != defaultGroup || p.Format() != config.FormatYAML {
		t.Errorf("unexpected defaults: group=%q format=%q", p.cfg.Group, p.Format())
	}
}

func TestBuildClientConfig_SafetyDefaults(t *testing.T) {
	cfg, err := normalizeAndValidateConfig(Config{
		Addrs:       []string{"https://mse-demo.nacos.aliyuncs.com:8848"},
		Namespace:   "prod-ns",
		DataID:      "order-svc.yaml",
		AccessKey:   "mock-ak",
		SecretKey:   "mock-sk",
		RAMRoleName: "mock-role",
		Username:    "mock-user",
		Password:    "mock-password",
	})
	if err != nil {
		t.Fatalf("normalizeAndValidateConfig() error = %v", err)
	}

	cc := buildClientConfig(cfg)
	if !cc.NotLoadCacheAtStart || !cc.DisableUseSnapShot {
		t.Fatal("expected NotLoadCacheAtStart=true and DisableUseSnapShot=true for fail-fast safety")
	}
	if cc.NamespaceId != "prod-ns" || cc.AccessKey != "mock-ak" || cc.Username != "mock-user" {
		t.Errorf("unexpected client config fields: %+v", cc)
	}

	servers, err := buildServerConfigs(cfg.Addrs)
	if err != nil || len(servers) != 1 {
		t.Fatalf("buildServerConfigs() = (%+v, %v)", servers, err)
	}
	if servers[0].Scheme != "https" || servers[0].IpAddr != "mse-demo.nacos.aliyuncs.com" || servers[0].Port != 8848 {
		t.Errorf("unexpected server config: %+v", servers[0])
	}
	// 未显式指定路径时必须保留 Nacos SDK 默认 ContextPath "/nacos"，否则真实环境会 404
	if servers[0].ContextPath != "/nacos" {
		t.Errorf("ContextPath = %q, want default \"/nacos\"", servers[0].ContextPath)
	}

	customServers, err := buildServerConfigs([]string{"http://127.0.0.1:8848/custom-nacos/"})
	if err != nil || customServers[0].ContextPath != "/custom-nacos" {
		t.Errorf("custom ContextPath = %+v, err = %v", customServers, err)
	}
}

func TestProvider_LoadAndClose(t *testing.T) {
	fetcher := &mockFetcher{
		content: "server:\n  port: 9000\n",
	}

	p, err := NewProvider(Config{
		Addrs:     []string{"127.0.0.1:8848"},
		Namespace: "prod",
		Group:     "APP_GROUP",
		DataID:    "server.yaml",
	})
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	p.builder = func(_ Config) (configFetcher, error) { return fetcher, nil }

	type appCfg struct {
		Server struct {
			Port int `mapstructure:"port"`
		} `mapstructure:"server"`
	}

	loader := config.NewLoader(
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithProvider(p),
		config.WithStrictKeys(),
	)

	var cfg appCfg
	if err := loader.LoadContext(context.Background(), "", &cfg); err != nil {
		t.Fatalf("LoadContext() error = %v", err)
	}
	if cfg.Server.Port != 9000 {
		t.Errorf("Port = %d, want 9000", cfg.Server.Port)
	}
	if fetcher.lastReq.DataId != "server.yaml" || fetcher.lastReq.Group != "APP_GROUP" {
		t.Errorf("unexpected Nacos fetch param: %+v", fetcher.lastReq)
	}

	// 验证幂等关闭
	if err := p.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if fetcher.closed.Load() != 1 {
		t.Errorf("CloseClient() called %d times, want 1", fetcher.closed.Load())
	}
}

func TestProvider_EmptyAndTimeout(t *testing.T) {
	t.Run("empty content fails fast", func(t *testing.T) {
		p, err := NewProvider(Config{Addrs: []string{"127.0.0.1:8848"}, DataID: "empty.yaml"})
		if err != nil {
			t.Fatal(err)
		}
		p.builder = func(_ Config) (configFetcher, error) { return &mockFetcher{content: "   "}, nil }

		_, err = p.Load(context.Background())
		if !errors.Is(err, ErrEmptyContent) {
			t.Fatalf("expected ErrEmptyContent, got %v", err)
		}
	})

	t.Run("context timeout cancels Load", func(t *testing.T) {
		p, err := NewProvider(Config{Addrs: []string{"127.0.0.1:8848"}, DataID: "slow.yaml"})
		if err != nil {
			t.Fatal(err)
		}
		p.builder = func(_ Config) (configFetcher, error) {
			return &mockFetcher{delay: 300 * time.Millisecond, content: "ok: true"}, nil
		}

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		_, err = p.Load(ctx)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
	})
}

func TestNewProviderFromEnv(t *testing.T) {
	t.Setenv("CONFIG_NACOS_ADDR", "127.0.0.1:8848, 127.0.0.2:8848")
	t.Setenv("CONFIG_NACOS_NAMESPACE", "uat")
	t.Setenv("CONFIG_NACOS_GROUP", "SVC")
	t.Setenv("CONFIG_NACOS_DATAID", "api.yaml")
	t.Setenv("CONFIG_NACOS_USERNAME", "mock-user")
	t.Setenv("CONFIG_NACOS_PASSWORD", "mock-password")
	t.Setenv("CONFIG_NACOS_TIMEOUT", "5s")

	p, err := NewProviderFromEnv()
	if err != nil {
		t.Fatalf("NewProviderFromEnv() error = %v", err)
	}
	if len(p.cfg.Addrs) != 2 || p.cfg.Namespace != "uat" || p.cfg.Timeout != 5*time.Second {
		t.Errorf("unexpected env config: %+v", p.cfg)
	}
	if p.Name() != "nacos:uat/SVC/api.yaml" {
		t.Errorf("Name() = %q, want %q", p.Name(), "nacos:uat/SVC/api.yaml")
	}
}

func TestParseServerAddr_EdgeCases(t *testing.T) {
	scHTTPS, err := parseServerAddr("https://nacos.internal")
	if err != nil || scHTTPS.Scheme != "https" || scHTTPS.Port != defaultPort || scHTTPS.ContextPath != "/nacos" {
		t.Errorf("https default port = (%+v, %v)", scHTTPS, err)
	}
	scHTTP, err := parseServerAddr("http://nacos.internal")
	if err != nil || scHTTP.Scheme != "http" || scHTTP.Port != defaultPort {
		t.Errorf("http default port = (%+v, %v)", scHTTP, err)
	}
	scBare, err := parseServerAddr("10.0.0.1")
	if err != nil || scBare.Port != 8848 || scBare.IpAddr != "10.0.0.1" {
		t.Errorf("bare host default port = (%+v, %v)", scBare, err)
	}
	if _, err := parseServerAddr("127.0.0.1:notaport"); err == nil {
		t.Error("expected error for non-numeric port")
	}
	if _, err := buildServerConfigs([]string{"127.0.0.1:badport"}); err == nil {
		t.Error("expected buildServerConfigs error for bad port")
	}
	if got := splitCSV(" a , , b , "); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("splitCSV() = %v, want [a b]", got)
	}
}

func TestProvider_LoadAfterCloseAndEnvBootstrapFailFast(t *testing.T) {
	p, err := NewProvider(Config{Addrs: []string{"127.0.0.1:8848"}, DataID: "svc.yaml"})
	if err != nil {
		t.Fatal(err)
	}
	p.builder = func(_ Config) (configFetcher, error) { return &mockFetcher{content: "a: 1"}, nil }
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Load(context.Background()); err == nil {
		t.Error("expected error when Load() called after Close()")
	}

	// 验证 init() 注册的 nacos factory 在 CONFIG_PROVIDERS=nacos 但缺少必填配置时 Fail-Fast
	t.Setenv("CONFIG_PROVIDERS", "nacos")
	t.Setenv("CONFIG_NACOS_ADDR", "")
	t.Setenv("CONFIG_NACOS_ENDPOINT", "")
	t.Setenv("CONFIG_NACOS_DATAID", "")
	loader := config.NewLoader(config.WithOptionalFile(), config.WithoutEnv(), config.WithEnvBootstrap())
	var out map[string]any
	if err := loader.LoadContext(context.Background(), "", &out); err == nil {
		t.Error("expected fail-fast error when CONFIG_PROVIDERS=nacos lacks required env vars")
	}
}
