# Config

Stateless, layered, pluggable configuration loader built on `knadh/koanf/v2`.

## Features

- **Single source of truth**: Base YAML file (`config/server.yaml`) or embedded `//go:embed` defaults (`WithDefaultYAML`) — no struct `default` tag drift.
- **Stateless & concurrent-safe**: `Loader` is immutable; every `LoadContext` / `Render` uses an isolated configuration tree.
- **Strict decoding**: `ZeroFields: true`, `WeaklyTypedInput: false`, optional `WithStrictKeys()` (`ErrorUnused: true`), case-preserving dynamic maps, and `UseNumber()` JSON big-integer fidelity.
- **Unified `${<scheme>:<target>}` placeholders**: Supports both full-value replacement and inline DSN splicing (e.g., `mysql://${kms:db/order_rw#AccountName}:${kms:db/order_rw#AccountPassword}@host/db`), `$$` escaping, single-pass non-recursive anti-injection, and automatic error/diagnostic redaction (`RenderRedacted`).
- **Built-in zero-dependency resolvers**:
  - `${secretfile:/run/secrets/...}` sandboxed via Go 1.26 `os.Root` allowlist, regular-file check, and 1 MiB limit.
  - `${env:VAR}` with `CONFIG_*` bootstrap variable isolation.
- **Pluggable remote providers & secret resolvers**: Independent sub-modules (`config/provider/nacos`, `config/resolver/alikms`) keep the root module free of cloud SDKs.

## Quick Start

```go
package main

import (
	"context"
	"time"

	"github.com/chinayin/gox/config"
)

type AppConfig struct {
	Server struct {
		Host        string        `mapstructure:"host"`
		Port        int           `mapstructure:"port"`
		ReadTimeout time.Duration `mapstructure:"read_timeout"`
	} `mapstructure:"server"`
}

func main() {
	loader := config.NewLoader(
		config.WithEnvPrefix("APP"),
		config.WithEnvDelimiter("__"),
		config.WithStrictKeys(),
	)

	var cfg AppConfig
	if err := loader.LoadContext(context.Background(), "config/server.yaml", &cfg); err != nil {
		panic(err)
	}
}
```

## Loading Priority (Low → High)

1. `WithDefaultYAML(data)` (optional `//go:embed` base)
2. Main config file `path` (skippable via `WithOptionalFile()`)
3. `WithOverlayFiles(paths...)` (optional environment overlays)
4. Remote `Provider` layers (`WithProvider` / `WithEnvBootstrap`)
5. Local override `<name>.local.yaml` (disable via `WithoutLocalFile()`)
6. `${<scheme>:<target>}` single-pass resolution
7. Environment variable overrides (`WithoutEnv()` to disable; `CONFIG_*` always excluded)
8. Strict `mapstructure/v2` unmarshal (with plaintext redaction on tainted fields)
9. `Validatable.Validate()`

## Generic Directory Loading

```go
cfgs, err := config.LoadDirectory[AppConfig](ctx, loader, "configs/services")
```

中文文档请查看 [README_zh.md](./README_zh.md).
