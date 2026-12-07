//go:build e2e

package alikms_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chinayin/gox/config"
	"github.com/chinayin/gox/config/resolver/alikms"
)

// TestAliKMS_E2E 连接真实阿里云 KMS 3.0（AAP ClientKey）执行端到端验证。
// 运行方式（E2E_KMS_* 仅为测试脚本参数，业务代码请通过 boot.yaml 或 Go 结构体传参；
// 日志与断言均严格脱敏，不输出明文凭据或真实 Endpoint）：
//
//	export E2E_KMS_REGION="cn-hangzhou"
//	export E2E_KMS_ENDPOINT="<instanceId>.cryptoservice.kms.aliyuncs.com"
//	export E2E_KMS_CA_FILE="/path/to/PrivateCA.pem" # 可选
//	export E2E_KMS_CLIENT_KEY_FILE="/path/to/clientKey.json"
//	export E2E_KMS_CLIENT_KEY_PASSWORD_FILE="/path/to/pass.txt" # 或 E2E_KMS_CLIENT_KEY_PASSWORD
//	export E2E_KMS_PREFIX="dev" # 可选
//	export E2E_KMS_SECRET_TARGET="db/test#AccountPassword" # 或不带 #key 的凭据名
//	go test -tags=e2e -v -race ./...
func TestAliKMS_E2E(t *testing.T) {
	cfg, target := e2eKMSConfigFromTestEnv(t)

	res, err := alikms.NewResolver(cfg)
	if err != nil {
		t.Fatalf("NewResolver() error = %v", err)
	}
	defer func() {
		if closeErr := res.Close(); closeErr != nil {
			t.Errorf("Close() error = %v", closeErr)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. 验证通过 config.Loader 展开整值与内嵌拼接（如 DSN）
	type e2eCfg struct {
		SecretVal string `mapstructure:"secret_val"`
		InlineURL string `mapstructure:"inline_url"`
	}
	yamlData := []byte("secret_val: \"${kms:" + target + "}\"\ninline_url: \"scheme://u:${kms:" + target + "}@host/db\"\n")

	loader := config.NewLoader(
		config.WithDefaultYAML(yamlData),
		config.WithOptionalFile(),
		config.WithoutEnv(),
		config.WithResolver(res),
		config.WithStrictKeys(),
		config.WithTimeout(15*time.Second),
	)

	var got e2eCfg
	if err := loader.LoadContext(ctx, "", &got); err != nil {
		t.Fatalf("LoadContext() error = %v", err)
	}
	if got.SecretVal == "" || strings.Contains(got.SecretVal, "${kms:") {
		t.Fatal("secret value was not resolved")
	}
	if !strings.HasPrefix(got.InlineURL, "scheme://u:") || !strings.HasSuffix(got.InlineURL, "@host/db") {
		t.Fatal("inline interpolation failed")
	}
	t.Logf("alikms resolve ok: secret_len=%d", len(got.SecretVal))

	// 2. 验证 RenderRedacted 彻底遮蔽真实明文
	redacted, err := loader.RenderRedacted(ctx, "")
	if err != nil {
		t.Fatalf("RenderRedacted() error = %v", err)
	}
	if redacted["secret_val"] != "******" || redacted["inline_url"] != "******" {
		t.Fatal("RenderRedacted did not mask resolved KMS secrets")
	}

	// 3. 验证解码错类型时报错绝不泄露真实明文
	type wrongTypeCfg struct {
		SecretVal int `mapstructure:"secret_val"`
	}
	var bad wrongTypeCfg
	err = loader.LoadContext(ctx, "", &bad)
	if !errors.Is(err, config.ErrUnmarshalFailed) {
		t.Fatalf("expected ErrUnmarshalFailed for string->int mismatch, got %v", err)
	}
	if len(got.SecretVal) >= 3 && strings.Contains(err.Error(), got.SecretVal) {
		t.Fatal("SECURITY VIOLATION: real secret plaintext leaked in unmarshal error")
	}

	// 4. 验证不存在的凭据名 Fail-Fast
	if _, err := res.Resolve(ctx, "gox-e2e-definitely-not-exist-secret"); err == nil {
		t.Error("expected error for non-existent KMS secret, got nil")
	}
}

// TestAliKMS_BootFile_E2E 验证通过独立 boot.yaml（WithBootFile）自动装配真实阿里云 KMS。
func TestAliKMS_BootFile_E2E(t *testing.T) {
	cfg, target := e2eKMSConfigFromTestEnv(t)

	bootPath := filepath.Join(t.TempDir(), "boot.yaml")
	if err := os.WriteFile(bootPath, []byte(buildE2EKMSBootYAML(cfg)), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	loader := config.NewLoader(
		config.WithDefaultYAML([]byte("secret_val: \"${kms:"+target+"}\"\n")),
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
	if redacted["secret_val"] != "******" {
		t.Fatal("WithBootFile RenderRedacted did not mask KMS secret")
	}
	t.Log("boot.yaml alikms ok")
}

func e2eKMSConfigFromTestEnv(t *testing.T) (alikms.Config, string) {
	t.Helper()
	target := strings.TrimSpace(os.Getenv("E2E_KMS_SECRET_TARGET"))
	keyFile := strings.TrimSpace(os.Getenv("E2E_KMS_CLIENT_KEY_FILE"))
	if target == "" || keyFile == "" {
		t.Skip("skip e2e: set E2E_KMS_CLIENT_KEY_FILE and E2E_KMS_SECRET_TARGET to run")
	}
	return alikms.Config{
		RegionID:              strings.TrimSpace(os.Getenv("E2E_KMS_REGION")),
		Endpoint:              strings.TrimSpace(os.Getenv("E2E_KMS_ENDPOINT")),
		CAFile:                strings.TrimSpace(os.Getenv("E2E_KMS_CA_FILE")),
		ClientKeyFile:         keyFile,
		ClientKeyPasswordFile: strings.TrimSpace(os.Getenv("E2E_KMS_CLIENT_KEY_PASSWORD_FILE")),
		ClientKeyPassword:     os.Getenv("E2E_KMS_CLIENT_KEY_PASSWORD"),
		Prefix:                strings.TrimSpace(os.Getenv("E2E_KMS_PREFIX")),
	}, target
}

func buildE2EKMSBootYAML(cfg alikms.Config) string {
	var b strings.Builder
	b.WriteString("kms:\n")
	if cfg.RegionID != "" {
		fmt.Fprintf(&b, "  region_id: %q\n", cfg.RegionID)
	}
	if cfg.Endpoint != "" {
		fmt.Fprintf(&b, "  endpoint: %q\n", cfg.Endpoint)
	}
	if cfg.CAFile != "" {
		fmt.Fprintf(&b, "  ca_file: %q\n", cfg.CAFile)
	}
	fmt.Fprintf(&b, "  client_key_file: %q\n", cfg.ClientKeyFile)
	if cfg.ClientKeyPasswordFile != "" {
		fmt.Fprintf(&b, "  client_key_password_file: %q\n", cfg.ClientKeyPasswordFile)
	}
	if cfg.ClientKeyPassword != "" {
		fmt.Fprintf(&b, "  client_key_password: %q\n", cfg.ClientKeyPassword)
	}
	if cfg.Prefix != "" {
		fmt.Fprintf(&b, "  prefix: %q\n", cfg.Prefix)
	}
	return b.String()
}
