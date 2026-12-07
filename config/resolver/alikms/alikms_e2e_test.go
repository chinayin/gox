//go:build e2e

package alikms_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/chinayin/gox/config"
	"github.com/chinayin/gox/config/resolver/alikms"
)

// TestAliKMS_E2E 连接真实阿里云 KMS 3.0（AAP ClientKey）执行端到端验证。
// 运行方式（日志与断言均严格脱敏，不输出明文凭据或真实 Endpoint）：
//
//	export CONFIG_KMS_REGION="cn-hangzhou"
//	export CONFIG_KMS_ENDPOINT="<instanceId>.cryptoservice.kms.aliyuncs.com"
//	export CONFIG_KMS_CA_FILE="/path/to/PrivateCA.pem" # 可选
//	export CONFIG_KMS_CLIENT_KEY_FILE="/path/to/clientKey.json"
//	export CONFIG_KMS_CLIENT_KEY_PASSWORD_FILE="/path/to/pass.txt" # 或 CONFIG_KMS_CLIENT_KEY_PASSWORD
//	export CONFIG_KMS_PREFIX="dev" # 可选
//	export E2E_KMS_SECRET_TARGET="db/test#AccountPassword" # 或不带 #key 的凭据名
//	go test -tags=e2e -v -race ./...
func TestAliKMS_E2E(t *testing.T) {
	target := strings.TrimSpace(os.Getenv("E2E_KMS_SECRET_TARGET"))
	if target == "" || os.Getenv("CONFIG_KMS_CLIENT_KEY_FILE") == "" {
		t.Skip("skip e2e: set CONFIG_KMS_CLIENT_KEY_FILE and E2E_KMS_SECRET_TARGET to run")
	}

	res, err := alikms.NewResolverFromEnv()
	if err != nil {
		t.Fatalf("NewResolverFromEnv() error = %v", err)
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

	var cfg e2eCfg
	if err := loader.LoadContext(ctx, "", &cfg); err != nil {
		t.Fatalf("LoadContext() error = %v", err)
	}
	if cfg.SecretVal == "" || strings.Contains(cfg.SecretVal, "${kms:") {
		t.Fatal("secret value was not resolved")
	}
	if !strings.HasPrefix(cfg.InlineURL, "scheme://u:") || !strings.HasSuffix(cfg.InlineURL, "@host/db") {
		t.Fatal("inline interpolation failed")
	}
	t.Logf("alikms resolve ok: secret_len=%d", len(cfg.SecretVal))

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
	if len(cfg.SecretVal) >= 3 && strings.Contains(err.Error(), cfg.SecretVal) {
		t.Fatal("SECURITY VIOLATION: real secret plaintext leaked in unmarshal error")
	}

	// 4. 验证不存在的凭据名 Fail-Fast
	if _, err := res.Resolve(ctx, "gox-e2e-definitely-not-exist-secret"); err == nil {
		t.Error("expected error for non-existent KMS secret, got nil")
	}
}
