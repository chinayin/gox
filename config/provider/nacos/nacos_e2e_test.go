//go:build e2e

package nacos_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chinayin/gox/config"
	"github.com/chinayin/gox/config/provider/nacos"
)

// TestNacos_E2E 连接真实 Nacos（自建或阿里云 MSE）执行端到端验证。
// 运行方式：
//
//	export CONFIG_NACOS_ADDR="host:8848" # 或 CONFIG_NACOS_ENDPOINT
//	export CONFIG_NACOS_NAMESPACE="..."
//	export CONFIG_NACOS_GROUP="DEFAULT_GROUP"
//	export CONFIG_NACOS_DATAID="..."
//	# 自建鉴权：CONFIG_NACOS_USERNAME / CONFIG_NACOS_PASSWORD
//	# MSE 鉴权：CONFIG_NACOS_ACCESS_KEY / CONFIG_NACOS_SECRET_KEY / CONFIG_NACOS_REGION
//	go test -tags=e2e -v -race ./...
func TestNacos_E2E(t *testing.T) {
	if os.Getenv("CONFIG_NACOS_ADDR") == "" && os.Getenv("CONFIG_NACOS_ENDPOINT") == "" {
		t.Skip("skip e2e: set CONFIG_NACOS_ADDR or CONFIG_NACOS_ENDPOINT to run")
	}

	prov, err := nacos.NewProviderFromEnv()
	if err != nil {
		t.Fatalf("NewProviderFromEnv() error = %v", err)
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
	var addrs []string
	if rawAddr := strings.TrimSpace(os.Getenv("CONFIG_NACOS_ADDR")); rawAddr != "" {
		for item := range strings.SplitSeq(rawAddr, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				addrs = append(addrs, trimmed)
			}
		}
	}
	missingProv, err := nacos.NewProvider(nacos.Config{
		Addrs:     addrs,
		Endpoint:  os.Getenv("CONFIG_NACOS_ENDPOINT"),
		RegionID:  os.Getenv("CONFIG_NACOS_REGION"),
		Namespace: os.Getenv("CONFIG_NACOS_NAMESPACE"),
		Group:     os.Getenv("CONFIG_NACOS_GROUP"),
		DataID:    "gox-e2e-definitely-not-exist-config.yaml",
		Username:  os.Getenv("CONFIG_NACOS_USERNAME"),
		Password:  os.Getenv("CONFIG_NACOS_PASSWORD"),
		AccessKey: os.Getenv("CONFIG_NACOS_ACCESS_KEY"),
		SecretKey: os.Getenv("CONFIG_NACOS_SECRET_KEY"),
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewProvider(missing) error = %v", err)
	}
	defer func() { _ = missingProv.Close() }()

	if _, err := missingProv.Load(ctx); err == nil {
		t.Error("expected error for non-existent DataID, got nil")
	}
}

// TestNacos_EnvBootstrap_E2E 验证通过 blank import + CONFIG_PROVIDERS=nacos 自动装配真实 Nacos。
func TestNacos_EnvBootstrap_E2E(t *testing.T) {
	if os.Getenv("CONFIG_NACOS_ADDR") == "" && os.Getenv("CONFIG_NACOS_ENDPOINT") == "" {
		t.Skip("skip e2e: set CONFIG_NACOS_ADDR or CONFIG_NACOS_ENDPOINT to run")
	}
	t.Setenv("CONFIG_PROVIDERS", "nacos")

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	loader := config.NewLoader(
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithEnvBootstrap(),
		config.WithTimeout(15*time.Second),
	)
	redacted, err := loader.RenderRedacted(ctx, "")
	if err != nil {
		t.Fatalf("WithEnvBootstrap RenderRedacted() error = %v", err)
	}
	if len(redacted) == 0 {
		t.Fatal("WithEnvBootstrap RenderRedacted() returned empty map")
	}
	t.Logf("env bootstrap nacos ok: top_level_keys=%d", len(redacted))
}
