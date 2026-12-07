# Config

基于 `knadh/koanf/v2` 构建的无状态、分层、可插拔 Go 配置加载库。

## 核心特性

- **单一信源**：基准配置文件（`config/server.yaml`）或内嵌 `//go:embed` 默认字节（`WithDefaultYAML`），彻底消除 `default` tag 多信源漂移。
- **无状态并发安全**：`Loader` 创建后不可变，每次 `LoadContext` / `Render` 使用独立配置树，支持多 goroutine 并发安全复用。
- **严格解码**：`ZeroFields: true`、`WeaklyTypedInput: false`、可选 `WithStrictKeys()`（拼错键 Fail-Fast）、动态 map 原样保留大小写、JSON 使用 `UseNumber()` 保留 64 位大整数精度。
- **统一 `${<scheme>:<target>}` 占位符**：同时支持整值替换与 DSN 内嵌拼接（如 `mysql://${kms:db/order_rw#AccountName}:${kms:db/order_rw#AccountPassword}@host/db`）、`$$` 转义、单次非递归防注入，以及报错与 `RenderRedacted` 自动脱敏。
- **内置零依赖 Resolver**：
  - `${secretfile:/run/secrets/...}`：基于 Go 1.26 `os.Root` 根目录白名单沙箱、常规文件校验与 1 MiB 上限保护。
  - `${env:VAR}`：显式读取环境变量（禁止读取 `CONFIG_*` 引导变量），缺失 Fail-Fast。
- **独立插件子模块**：远端提供者与云 KMS 解析器位于独立子模块（`config/provider/nacos`、`config/resolver/alikms`），根模块零云 SDK 依赖。

## 快速开始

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

## 加载优先级（从低到高）

1. `WithDefaultYAML(data)`（可选内嵌默认基底）
2. 主配置文件 `path`（开启 `WithOptionalFile()` 时可跳过）
3. `WithOverlayFiles(paths...)`（可选多环境覆盖文件）
4. 远端 `Provider` 覆盖层（`WithProvider` / `WithEnvBootstrap`）
5. 同目录 `<name>.local.yaml`（可通过 `WithoutLocalFile()` 禁用）
6. 配置层 `${<scheme>:<target>}` 单次非递归展开
7. 环境变量覆写（始终剔除 `CONFIG_*`；默认不触发 `${...}` 展开）
8. 严格 `mapstructure/v2` 反序列化（命中 `taintedPaths` 自动脱敏报错）
9. `Validatable.Validate()` 业务强校验

## 泛型目录加载

```go
cfgs, err := config.LoadDirectory[AppConfig](ctx, loader, "configs/services")
```

English documentation: [README.md](./README.md).
