package nacos

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chinayin/gox/config"
	"github.com/nacos-group/nacos-sdk-go/v2/vo"
)

type mockFetcher struct {
	content   string
	byDataID  map[string]string
	err       error
	delay     time.Duration
	closed    atomic.Int32
	lastReq   vo.ConfigParam
	callCount atomic.Int32
}

func (m *mockFetcher) GetConfig(param vo.ConfigParam) (string, error) {
	m.callCount.Add(1)
	m.lastReq = param
	if m.delay > 0 {
		time.Sleep(m.delay)
	}
	if m.err != nil {
		return "", m.err
	}
	if m.byDataID != nil {
		return m.byDataID[param.DataId], nil
	}
	return m.content, nil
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
	if _, err := NewProvider(Config{Addrs: []string{"127.0.0.1:8848"}, DataIDs: []string{"a.yaml", "b.yaml"}}); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("multiple data_ids in NewProvider error = %v, want ErrInvalidConfig", err)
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

func TestBuildClientConfig_SafetyDefaultsAndSnapshotOption(t *testing.T) {
	cfg, _, err := normalizeAndValidateConfig(Config{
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
		t.Fatal("expected NotLoadCacheAtStart=true and DisableUseSnapShot=true by default")
	}
	if cc.NamespaceId != "prod-ns" || cc.AccessKey != "mock-ak" || cc.Username != "mock-user" {
		t.Errorf("unexpected client config fields: %+v", cc)
	}

	// 验证显式开启 AllowSnapshotFallback 与自定义 CacheDir/LogDir
	cfgFallback, _, err := normalizeAndValidateConfig(Config{
		Addrs:                 []string{"127.0.0.1:8848"},
		DataID:                "order-svc.yaml",
		AllowSnapshotFallback: true,
		CacheDir:              "/tmp/custom-nacos-cache",
		LogDir:                "/tmp/custom-nacos-log",
		LogLevel:              "error",
	})
	if err != nil {
		t.Fatalf("normalizeAndValidateConfig(fallback) error = %v", err)
	}
	ccFallback := buildClientConfig(cfgFallback)
	if ccFallback.NotLoadCacheAtStart || ccFallback.DisableUseSnapShot {
		t.Fatal("expected snapshot fallback enabled when AllowSnapshotFallback=true")
	}
	if ccFallback.CacheDir != "/tmp/custom-nacos-cache" || ccFallback.LogDir != "/tmp/custom-nacos-log" || ccFallback.LogLevel != "error" {
		t.Errorf("unexpected custom dirs/level: %+v", ccFallback)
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
	p.shared.builder = func(_ Config) (configFetcher, error) { return fetcher, nil }

	if p.Name() != "nacos:prod/APP_GROUP/server.yaml" {
		t.Errorf("Name() = %q", p.Name())
	}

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

	// 验证幂等关闭与关闭后拒绝加载
	if err := p.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := p.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if fetcher.closed.Load() != 1 {
		t.Errorf("CloseClient() called %d times, want 1", fetcher.closed.Load())
	}
	if _, err := p.Load(context.Background()); err == nil {
		t.Error("expected error when Load() called after Close()")
	}
}

func TestNewProviders_MultiDataIDsSharedClientAndMergeOrder(t *testing.T) {
	var builderCalls atomic.Int32
	fetcher := &mockFetcher{
		byDataID: map[string]string{
			"common.yaml":   "app:\n  name: base\n  port: 8080\n",
			"override.json": `{"app":{"port":9090}}`,
		},
	}

	ps, err := NewProviders(Config{
		Addrs:   []string{"127.0.0.1:8848"},
		DataIDs: []string{"common.yaml", "override.json"},
	})
	if err != nil {
		t.Fatalf("NewProviders() error = %v", err)
	}
	if len(ps) != 2 {
		t.Fatalf("len(ps) = %d, want 2", len(ps))
	}
	if ps[0].Format() != config.FormatYAML || ps[1].Format() != config.FormatJSON {
		t.Errorf("formats = (%q, %q), want (yaml, json)", ps[0].Format(), ps[1].Format())
	}
	ps[0].shared.builder = func(_ Config) (configFetcher, error) {
		builderCalls.Add(1)
		return fetcher, nil
	}

	type svcCfg struct {
		App struct {
			Name string `mapstructure:"name"`
			Port int    `mapstructure:"port"`
		} `mapstructure:"app"`
	}
	loader := config.NewLoader(
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithProvider(ps[0], ps[1]),
		config.WithStrictKeys(),
	)
	var cfg svcCfg
	if err := loader.LoadContext(context.Background(), "", &cfg); err != nil {
		t.Fatalf("LoadContext() error = %v", err)
	}
	if cfg.App.Name != "base" || cfg.App.Port != 9090 {
		t.Errorf("merged multi-data-id cfg = %+v, want (base, 9090)", cfg.App)
	}
	// 多个 data_ids 复用单一底层客户端
	if builderCalls.Load() != 1 {
		t.Errorf("builderCalls = %d, want 1", builderCalls.Load())
	}

	// 关闭第一个 Provider 不应释放底层连接；关闭最后一个才释放
	_ = ps[0].Close()
	if fetcher.closed.Load() != 0 {
		t.Fatalf("shared client closed early: %d", fetcher.closed.Load())
	}
	_ = ps[1].Close()
	if fetcher.closed.Load() != 1 {
		t.Fatalf("shared client close count = %d, want 1", fetcher.closed.Load())
	}
}

func TestProvider_EmptyAndTimeout(t *testing.T) {
	t.Run("empty content fails fast", func(t *testing.T) {
		p, err := NewProvider(Config{Addrs: []string{"127.0.0.1:8848"}, DataID: "empty.yaml"})
		if err != nil {
			t.Fatal(err)
		}
		p.shared.builder = func(_ Config) (configFetcher, error) { return &mockFetcher{content: "   "}, nil }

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
		p.shared.builder = func(_ Config) (configFetcher, error) {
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
}

func TestBootFileFactory_InvalidSectionFailsFast(t *testing.T) {
	dir := t.TempDir()
	bootPath := filepath.Join(dir, "boot.yaml")
	// 缺少 data_id/data_ids 且包含非法拼写键均应 Fail-Fast
	if err := os.WriteFile(bootPath, []byte("nacos:\n  addrs: [\"127.0.0.1:8848\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	loader := config.NewLoader(
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithBootFile(bootPath),
	)
	var out struct{}
	if err := loader.LoadContext(context.Background(), "", &out); err == nil {
		t.Error("expected fail-fast error when boot.yaml nacos section misses data_id")
	}
}
