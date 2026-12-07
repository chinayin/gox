# gox/config

[English](README.md)

基于 `knadh/koanf/v2` 与 `go-viper/mapstructure/v2` 的无状态、分层、可插拔配置加载器。

## 核心规则：覆盖优先级（低 -> 高）

> **越靠近当前运行实例，优先级越高。**

```text
仓库基础配置 (server.yaml)
  < 远端环境配置 (Nacos，可选)
    < 本机调试覆写 (server.local.yaml，不提交 Git)
      < 环境变量 (ENV)
```

*（高阶选项 `WithDefaultYAML` 位于 `server.yaml` 之下，`WithOverlayFiles` 位于 `server.yaml` 与远端 Nacos 之间。）*

## 核心特性

- **核心零重依赖**：`gox/config` 不依赖 Nacos / KMS / 云厂商 SDK；远端源与密钥解析拆分为独立子模块（`config/provider/nacos`、`config/resolver/alikms`），按需引入。
- **独立可选 `boot.yaml`**：基础设施引导配置（Nacos / KMS）独立放在 `config/boot.yaml`（`WithBootFile`），文件不存在自动静默跳过，`server.yaml` 保持 100% 纯业务配置。
- **无状态并发安全**：`Loader` 实例不可变，支持并发调用 `LoadContext` / `Render` / `RenderRedacted`。
- **严格类型安全**：`ZeroFields: true`、`WeaklyTypedInput: false`，支持 `WithStrictKeys()` 拦截拼错键。
- **统一 `${<scheme>:<target>}` 占位符**：支持整值与内嵌拼接（如 DSN）、`$$` 转义、单次非递归防注入；内置 `env` 与基于 `os.Root` 沙箱的 `secretfile`；解码错误与 `RenderRedacted` 自动脱敏。

## 快速开始

### 1. 本地文件 + `.local` + 环境变量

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

### 2. 可选 `boot.yaml` 接入 Nacos + AliKMS

按需匿名导入对应驱动子模块，传入 `config.WithBootFile("config/boot.yaml")` 即可：

```go
import (
    "github.com/chinayin/gox/config"
    _ "github.com/chinayin/gox/config/provider/nacos"
    _ "github.com/chinayin/gox/config/resolver/alikms"
)

loader := config.NewLoader(
    config.WithBootFile("config/boot.yaml"), // 文件不存在时自动静默跳过，退化为纯本地加载
    config.WithEnvPrefix("APP"),
    config.WithStrictKeys(),
)
defer loader.Close()

var cfg AppConfig
if err := loader.LoadContext(ctx, "config/server.yaml", &cfg); err != nil {
    log.Fatal(err)
}
```

`config/boot.yaml` 示例（支持同名 `config/boot.local.yaml`、`enabled: false` 开关以及 `${env:...}` / `${secretfile:...}`）：

```yaml
nacos:
  addrs: ["mse-example.nacos.aliyuncs.com:8848"]
  namespace: go-dev
  group: DEFAULT_GROUP
  data_ids: ["common.yaml", "order-svc.yaml"]
  # 敏感鉴权字段建议引用环境变量，避免明文进 Git：
  # username: "${env:NACOS_USERNAME}"
  # password: "${env:NACOS_PASSWORD}"

kms:
  region_id: cn-beijing
  endpoint: "kst-example.cryptoservice.kms.aliyuncs.com"
  prefix: dev
  client_key_file: /var/run/secrets/kms/clientKey.json
  client_key_password_file: /var/run/secrets/kms/pass.txt
```

本机断网/离线联调时无需改动 `boot.yaml`，只需新建不提交 Git 的 `config/boot.local.yaml` 关闭远端拉取：

```yaml
nacos:
  enabled: false
```

## 可选独立子模块

- [`config/provider/nacos`](provider/nacos/README_CN.md) — 开源自建 Nacos 与阿里云 MSE Nacos（`nacos-sdk-go/v2`）
- [`config/resolver/alikms`](resolver/alikms/README_CN.md) — 阿里云 KMS 3.0 凭据管家（`alibabacloud-secretsmanager-client-go-v2`）

## 进阶选项

- `WithDefaultYAML(data)`：配合 `//go:embed defaults.yaml` 提供最低优先级兜底默认配置。
- `WithOverlayFiles(paths...)`：在 `server.yaml` 与远端 Provider 之间插入多环境覆盖文件。
- `WithOptionalFile()` / `WithoutLocalFile()` / `WithoutEnv()` / `WithTagName(tag)`。
- `WithProvider(p...)` / `WithResolver(r...)`：不使用 `boot.yaml`，直接在 Go 代码中显式构造并注入。
- `WithFileResolverRoots(dirs...)`：自定义 `${secretfile:...}` 允许根目录白名单（默认 `["/run/secrets", "/etc/secrets"]`）。
- `WithAllowEnvRef(bool)`：控制环境变量覆写值是否触发 `${...}` 展开（默认 `false`）。
- `LoadDirectory[T](ctx, loader, dir)`：泛型加载目录下全部非 `.local` 配置文件。
