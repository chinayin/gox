//go:build e2e

package nacos_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinayin/gox/config"
	"github.com/chinayin/gox/config/provider/nacos"
)

// TestNacos_E2E 连接真实 Nacos（自建或阿里云 MSE）执行端到端验证。
// 运行方式（E2E_NACOS_* 仅为测试脚本参数，业务代码请通过 boot.yaml 或 Go 结构体传参）：
//
//	export E2E_NACOS_ADDR="host:8848" # 或 E2E_NACOS_ENDPOINT
//	export E2E_NACOS_NAMESPACE="..."
//	export E2E_NACOS_GROUP="DEFAULT_GROUP"
//	export E2E_NACOS_DATAID="..."
//	# 自建鉴权：E2E_NACOS_USERNAME / E2E_NACOS_PASSWORD
//	# MSE 鉴权：E2E_NACOS_ACCESS_KEY / E2E_NACOS_SECRET_KEY / E2E_NACOS_REGION
//	go test -tags=e2e -v -race ./...
func TestNacos_E2E(t *testing.T) {
	cfg := e2eConfigFromTestEnv(t)

	prov, err := nacos.NewProvider(cfg)
	if err != nil {
		t.Fatalf("NewProvider() error = %v", err)
	}
	defer func() {
		if closeErr := prov.Close(); closeErr != nil {
			t.Errorf("Close() error = %v", closeErr)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. 验证直接拉取非空配置字节
	rawBytes, err := prov.Load(ctx)
	if err != nil {
		t.Fatalf("Provider.Load() error = %v", err)
	}
	if len(rawBytes) == 0 {
		t.Fatal("Provider.Load() returned empty bytes")
	}
	t.Logf("nacos fetch ok: payload_bytes=%d", len(rawBytes))

	// 2. 验证接入 config.Loader.RenderRedacted（不打印任何明文敏感字段）
	loader := config.NewLoader(
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithProvider(prov),
		config.WithTimeout(15*time.Second),
	)
	redacted, err := loader.RenderRedacted(ctx, "")
	if err != nil {
		t.Fatalf("Loader.RenderRedacted() error = %v", err)
	}
	if len(redacted) == 0 {
		t.Fatal("Loader.RenderRedacted() returned empty map")
	}
	t.Logf("loader render redacted ok: top_level_keys=%d", len(redacted))

	// 3. 验证不存在的 DataID 触发 Fail-Fast（禁止静默成功）
	missingCfg := cfg
	missingCfg.DataID = "gox-e2e-definitely-not-exist-config.yaml"
	missingCfg.Timeout = 5 * time.Second
	missingProv, err := nacos.NewProvider(missingCfg)
	if err != nil {
		t.Fatalf("NewProvider(missing) error = %v", err)
	}
	defer func() { _ = missingProv.Close() }()

	if _, err := missingProv.Load(ctx); err == nil {
		t.Error("expected error for non-existent DataID, got nil")
	}
}

// TestNacos_BootFile_E2E 验证通过独立 boot.yaml（WithBootFile）自动装配真实 Nacos。
func TestNacos_BootFile_E2E(t *testing.T) {
	cfg := e2eConfigFromTestEnv(t)

	bootYAML := buildE2EBootYAML(cfg)
	bootPath := filepath.Join(t.TempDir(), "boot.yaml")
	if err := os.WriteFile(bootPath, []byte(bootYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	loader := config.NewLoader(
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithBootFile(bootPath),
		config.WithTimeout(15*time.Second),
	)
	defer func() {
		if closeErr := loader.Close(); closeErr != nil {
			t.Errorf("Loader.Close() error = %v", closeErr)
		}
	}()

	redacted, err := loader.RenderRedacted(ctx, "")
	if err != nil {
		t.Fatalf("WithBootFile RenderRedacted() error = %v", err)
	}
	if len(redacted) == 0 {
		t.Fatal("WithBootFile RenderRedacted() returned empty map")
	}
	t.Logf("boot.yaml nacos ok: top_level_keys=%d", len(redacted))
}

func e2eConfigFromTestEnv(t *testing.T) nacos.Config {
	t.Helper()
	rawAddr := strings.TrimSpace(os.Getenv("E2E_NACOS_ADDR"))
	endpoint := strings.TrimSpace(os.Getenv("E2E_NACOS_ENDPOINT"))
	if rawAddr == "" && endpoint == "" {
		t.Skip("skip e2e: set E2E_NACOS_ADDR or E2E_NACOS_ENDPOINT to run")
	}

	var addrs []string
	if rawAddr != "" {
		for item := range strings.SplitSeq(rawAddr, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				addrs = append(addrs, trimmed)
			}
		}
	}
	return nacos.Config{
		Addrs:     addrs,
		Endpoint:  endpoint,
		RegionID:  strings.TrimSpace(os.Getenv("E2E_NACOS_REGION")),
		Namespace: strings.TrimSpace(os.Getenv("E2E_NACOS_NAMESPACE")),
		Group:     strings.TrimSpace(os.Getenv("E2E_NACOS_GROUP")),
		DataID:    strings.TrimSpace(os.Getenv("E2E_NACOS_DATAID")),
		Username:  strings.TrimSpace(os.Getenv("E2E_NACOS_USERNAME")),
		Password:  os.Getenv("E2E_NACOS_PASSWORD"),
		AccessKey: strings.TrimSpace(os.Getenv("E2E_NACOS_ACCESS_KEY")),
		SecretKey: os.Getenv("E2E_NACOS_SECRET_KEY"),
	}
}

func buildE2EBootYAML(cfg nacos.Config) string {
	var b strings.Builder
	b.WriteString("nacos:\n")
	if len(cfg.Addrs) > 0 {
		b.WriteString("  addrs:\n")
		for _, a := range cfg.Addrs {
			fmt.Fprintf(&b, "    - %q\n", a)
		}
	}
	if cfg.Endpoint != "" {
		fmt.Fprintf(&b, "  endpoint: %q\n", cfg.Endpoint)
	}
	if cfg.RegionID != "" {
		fmt.Fprintf(&b, "  region_id: %q\n", cfg.RegionID)
	}
	if cfg.Namespace != "" {
		fmt.Fprintf(&b, "  namespace: %q\n", cfg.Namespace)
	}
	if cfg.Group != "" {
		fmt.Fprintf(&b, "  group: %q\n", cfg.Group)
	}
	fmt.Fprintf(&b, "  data_id: %q\n", cfg.DataID)
	if cfg.Username != "" {
		fmt.Fprintf(&b, "  username: %q\n", cfg.Username)
	}
	if cfg.Password != "" {
		fmt.Fprintf(&b, "  password: %q\n", cfg.Password)
	}
	if cfg.AccessKey != "" {
		fmt.Fprintf(&b, "  access_key: %q\n", cfg.AccessKey)
	}
	if cfg.SecretKey != "" {
		fmt.Fprintf(&b, "  secret_key: %q\n", cfg.SecretKey)
	}
	return b.String()
}
