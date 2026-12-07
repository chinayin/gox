# gox/config

[中文文档](README_zh.md)

Stateless, layered, pluggable configuration loader built on `knadh/koanf/v2` and `go-viper/mapstructure/v2`.

## Core Rule: Priority (Low -> High)

> Closer to the running instance = higher priority.

```text
server.yaml (repo defaults)
  < Nacos (remote env config, optional)
    < server.local.yaml (local dev override, git-ignored)
      < ENV (runtime override)
```

*(Advanced options `WithDefaultYAML` sits below `server.yaml`, and `WithOverlayFiles` sits between `server.yaml` and Nacos.)*

## Features

- **Zero heavy dependencies in core**: No Nacos / KMS / cloud SDKs in `gox/config`; opt into independent sub-modules (`config/provider/nacos`, `config/resolver/alikms`) only when needed.
- **Independent optional `boot.yaml`**: Infra bootstrap (`nacos`, `kms`) lives in `config/boot.yaml` (`WithBootFile`), silently skipped if absent, keeping `server.yaml` 100% pure business config.
- **Stateless & concurrent-safe**: `Loader` is immutable after creation; safe to call `LoadContext` / `Render` / `RenderRedacted` concurrently.
- **Strict decoding**: `ZeroFields: true`, `WeaklyTypedInput: false`, optional `WithStrictKeys()` (`ErrorUnused: true`).
- **Unified `${<scheme>:<target>}` references**: Supports full-value and inline interpolation (e.g. DSN), `$$` escaping, single-pass non-recursive expansion, built-in `env` and sandboxed `secretfile` (`os.Root`), and automatic redaction in errors and `RenderRedacted`.

## Quick Start

### 1. Local File + `.local` + ENV

```go
type AppConfig struct {
    Server struct {
        Port int `mapstructure:"port"`
    } `mapstructure:"server"`
}

func (c *AppConfig) Validate() error {
    if c.Server.Port <= 0 || c.Server.Port > 65535 {
        return fmt.Errorf("invalid port: %d", c.Server.Port)
    }
    return nil
}

loader := config.NewLoader(
    config.WithEnvPrefix("APP"),
    config.WithEnvDelimiter("__"),
    config.WithStrictKeys(),
)

var cfg AppConfig
if err := loader.LoadContext(ctx, "config/server.yaml", &cfg); err != nil {
    log.Fatal(err)
}
```

### 2. Optional `boot.yaml` for Nacos + AliKMS

Blank-import only the drivers you use, then pass `config.WithBootFile("config/boot.yaml")`:

```go
import (
    "github.com/chinayin/gox/config"
    _ "github.com/chinayin/gox/config/provider/nacos"
    _ "github.com/chinayin/gox/config/resolver/alikms"
)

loader := config.NewLoader(
    config.WithBootFile("config/boot.yaml"), // skipped silently if file does not exist
    config.WithEnvPrefix("APP"),
    config.WithStrictKeys(),
)
defer loader.Close()

var cfg AppConfig
if err := loader.LoadContext(ctx, "config/server.yaml", &cfg); err != nil {
    log.Fatal(err)
}
```

Example `config/boot.yaml` (supports `config/boot.local.yaml`, `enabled: false` toggle, and `${env:...}` / `${secretfile:...}`):

```yaml
nacos:
  addrs: ["mse-example.nacos.aliyuncs.com:8848"]
  namespace: go-dev
  group: DEFAULT_GROUP
  data_ids: ["common.yaml", "order-svc.yaml"]

kms:
  region_id: cn-beijing
  endpoint: "kst-example.cryptoservice.kms.aliyuncs.com"
  prefix: dev
  client_key_file: /var/run/secrets/kms/clientKey.json
  client_key_password_file: /var/run/secrets/kms/pass.txt
```

To disable Nacos locally without editing `boot.yaml`, add `config/boot.local.yaml`:

```yaml
nacos:
  enabled: false
```

## Optional Sub-Modules

- [`config/provider/nacos`](provider/nacos/README.md) — Open-source Nacos & Alibaba Cloud MSE Nacos (`nacos-sdk-go/v2`)
- [`config/resolver/alikms`](resolver/alikms/README.md) — Alibaba Cloud KMS 3.0 Secrets Manager (`alibabacloud-secretsmanager-client-go-v2`)

## Advanced Options

- `WithDefaultYAML(data)`: Embedded baseline defaults (`//go:embed defaults.yaml`) below `server.yaml`.
- `WithOverlayFiles(paths...)`: Extra file layers between `server.yaml` and remote providers.
- `WithOptionalFile()` / `WithoutLocalFile()` / `WithoutEnv()` / `WithTagName(tag)`.
- `WithProvider(p...)` / `WithResolver(r...)`: Explicit Go struct injection without `boot.yaml`.
- `WithFileResolverRoots(dirs...)`: Custom whitelist roots for `${secretfile:...}` (default: `["/run/secrets", "/etc/secrets"]`).
- `WithAllowEnvRef(bool)`: Whether ENV override values may trigger `${...}` expansion (default `false`).
- `LoadDirectory[T](ctx, loader, dir)`: Generic directory loader skipping `*.local.*`.
