# gox/config/resolver/alikms

[中文文档](README_CN.md)

Independent `gox/config.ScopedResolver` sub-module wrapping Alibaba Cloud's official `github.com/aliyun/alibabacloud-secretsmanager-client-go-v2` (AAP **ClientKey** authentication by default).

## Priority & Resolution Timing

```text
server.yaml  <  Nacos (optional)  <  server.local.yaml  <  ENV
```

- Resolves `${kms:...}` in memory in a **single non-recursive pass** after merging local files and remote providers (never writes plaintext secrets to disk).
- Uses `NewScope()` + `singleflight` per `LoadContext` / `Render`: multiple references to the same secret (e.g. `#AccountName` and `#AccountPassword` in one DSN) trigger only **1** KMS RPC, and the scope is discarded once loading finishes.
- All resolved paths are automatically tainted: `RenderRedacted` masks them as `******`, and decode/validation errors are sanitized to prevent plaintext leakage.

## Usage

### 1. Optional `config/boot.yaml` (Recommended)

```go
import (
    "github.com/chinayin/gox/config"
    _ "github.com/chinayin/gox/config/resolver/alikms"
)

loader := config.NewLoader(
    config.WithBootFile("config/boot.yaml"), // skipped silently if absent
    config.WithStrictKeys(),
)
defer loader.Close()

var cfg AppConfig
if err := loader.LoadContext(ctx, "config/server.yaml", &cfg); err != nil {
    log.Fatal(err)
}
```

Example `config/boot.yaml`:

```yaml
kms:
  region_id: "cn-beijing"
  endpoint: "kst-example.cryptoservice.kms.aliyuncs.com"
  # ca_file: "/etc/kms/PrivateCA.pem"                  # optional; defaults to SDK built-in CA by region_id
  client_key_file: "/var/run/secrets/kms/clientKey.json"
  client_key_password_file: "/var/run/secrets/kms/pass.txt"
  # client_key_password: "${env:KMS_CLIENT_KEY_PASS}"  # optional inline password (0600 temp file cleaned on Close)
  prefix: "dev"                                        # optional: dev / uat / prod / aws-us-dev / aws-sg-prod; empty = exact name
```

### 2. Explicit Go Struct

```go
res, err := alikms.NewResolver(alikms.Config{
    RegionID:              "cn-beijing",
    Endpoint:              "kst-example.cryptoservice.kms.aliyuncs.com",
    ClientKeyFile:         "/var/run/secrets/kms/clientKey.json",
    ClientKeyPasswordFile: "/var/run/secrets/kms/pass.txt",
    Prefix:                "prod",
})
if err != nil {
    log.Fatal(err)
}
defer res.Close()

loader := config.NewLoader(config.WithResolver(res), config.WithStrictKeys())
```

## Placeholder Syntax & Prefix Rules

Follows RFC 3986 order `<name>[?version=<stage>][#<json-key>]`, supporting both full-value and inline DSN interpolation:

```yaml
database:
  # prefix=prod -> fetches prod/db/core/order_rw (only 1 RPC per load)
  dsn: "mysql://${kms:db/core/order_rw#AccountName}:${kms:db/core/order_rw#AccountPassword}@rm-bp1.mysql.rds.aliyuncs.com:3306/order_db"
ai:
  # leading "/" is an absolute path and skips prefix (shared cross-env secret)
  ocr_key: "${kms:/shared/ai/ocr#api_key}"
```

- Empty `prefix`: looks up the exact secret name as written.
- Path traversal (`..`) is rejected.
- JSON scalar extraction uses `json.Decoder.UseNumber()` to preserve 64-bit integer precision.
