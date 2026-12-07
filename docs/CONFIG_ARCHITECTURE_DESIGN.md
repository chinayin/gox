# `gox/config` v1.x 独立配置架构设计方案（基于 `koanf/v2`）

> **状态**：已融合 Pro 独立架构评审意见，待终审拍板后进入 `v1.x` 分批编码落地
> **目标模块**：`github.com/chinayin/gox/config` 及独立扩展子模块 `config/provider/*`、`config/resolver/*`
> **前置架构约束**：遵循 [docs/ARCHITECTURE.md](./ARCHITECTURE.md) 的四条架构边界（薄层封装、根模块零云 SDK 依赖、重驱动独立 `go.mod`、冷路径确定性与 Fail-Fast）。

---

## 1. 概述与重构目标

### 1.1 为什么在 `v1.x` 彻底重构而不是在 Viper 上继续打补丁

旧版 `gox/config`（`v1.0.0`）基于 `spf13/viper` + `creasty/defaults`，在多个生产服务及远端配置/密钥分发演进中暴露出四类根因级障碍：

1. **环境变量盲区（`viper#761`）**：`AutomaticEnv()` 仅对已知键生效，迫使业务在 `config.yaml` 维护大量“禁止删除”的空占位键。
2. **强制全键小写（`viper#373`）**：`AllSettings()` 强制将所有 map key 转为小写，破坏动态 map（如 HTTP Headers、路由表、带大小写字符的业务键），且直接阻碍 `ref+` 递归解析。
3. **单体状态污染与下划线冲突**：`Loader` 复用同一 `*viper.Viper` 导致跨次加载串数据；`SetEnvKeyReplacer(".", "_")` 导致 YAML 键被迫禁止 `snake_case`，与仓库 `.golangci.yaml` 强制的 `tagliatelle`（`json`/`yaml`/`mapstructure` 统一 `snake_case`）直接冲突；传递依赖近 10 个包，频繁触发安全扫描 CVE。
4. **默认值多信源漂移**：`creasty/defaults` 的 struct `default` tag、`Defaultable` 代码默认层与仓库 `config.yaml` 多份并存且不互通，极易漂移，也会导致 `LoadContext` 与 `Render` 输出不一致。

**`v1.x` 架构定位**：不背历史技术债务，**完全移除 `spf13/viper`、`creasty/defaults`、`Defaultable` 与逃生舱 `GetViper()`**，基于 **`knadh/koanf/v2`** 构建 `gox` 完全独立、可插拔、生产级的新一代配置内核。

### 1.2 融合的高星社区设计模式

| 参考项目 | 吸收的核心思想 | 在 `gox/config` 中的落点 |
|---|---|---|
| **`knadh/koanf/v2`** | Provider / Parser 正交解耦、保留动态 map 大小写、轻量模块化、原生 `mapstructure/v2` | 底层配置树合并、YAML/Env/File/RawBytes 加载与严格反序列化内核 |
| **`opentelemetry-collector/confmap`** | `Provider` 统一抽象、确定性分层合并管线、防环保护与错误定位 | 单次无状态合并管道、错误分层不双包、`visited` 环检测 |
| **`go-kratos/kratos/v2/config`** | 极简配置源解耦、Functional Options 显式注入 | 显式 `WithProvider(...)` / `WithResolver(...)` 无全局可变状态装配 |
| **`helmfile/vals`** | `ref+<scheme>://` 标准化密钥引用 URI 协议 | 统一引用解析层 `Resolver`（内置 `file`/`env`，子模块扩展 `kms`/`kms-cipher`/`vault`） |

### 1.3 四个核心设计目标

1. **零债务薄封装**：对外只暴露 `gox/config` 自身契约，不泄漏 `*koanf.Koanf` 或任何第三方库类型。
2. **严格单一信源**：彻底移除 `default` tag 与 `Defaultable`，业务只二选一——容器化服务走“基准 `config.yaml` + 可选环境覆盖 + `.local.yaml` + Env”；单二进制 CLI 走“`//go:embed defaults.yaml` + `WithOptionalFile()`”。保证 `LoadContext` 与 `Render` 语义 100% 一致。
3. **全环境、跨语言同源**：本地离线、Docker Compose、ECS/虚拟机、K8s（ESO / ACK Secret Manager / CSI Driver 挂盘或进程内直连）共享同一套 YAML + `ref+` 协议；通过 `Render()` / `RenderRedacted()` 为独立仓库的跨语言工具 `cfgctl` 与启动诊断提供同源内核。
4. **纵深安全与确定性**：无状态并发安全、严格键校验（`ErrorUnused: true` + `ZeroFields: true` + `WeaklyTypedInput: false`）、`os.Root` 沙箱防任意文件读取、`taintedPaths` 防解码/校验报错回显明文密钥、远端强超时（默认 `10s`）与 Fail-Fast。

---

## 2. 模块拓扑、命名与多 `go.mod` 依赖治理

### 2.1 统一命名规范（`provider` + `resolver`）

- 放弃 `source`（避免与源码概念及 `gox/log` 的 `slog.Source` 冲突）。
- 统一采用成对正交命名，实现 **目录名 = 接口名 = Option 名** 三位一体：
  - **配置提供者**：目录 `config/provider/<name>`、接口 `config.Provider`、选项 `WithProvider(...)`、错误 `ErrProviderNotFound`。
  - **引用解析器**：目录 `config/resolver/<name>`、接口 `config.Resolver`（及可选 `config.ScopedResolver`）、选项 `WithResolver(...)`、错误 `ErrResolverNotFound`。

### 2.2 目录与子模块划分

```text
github.com/chinayin/gox/
├── go.mod                          # 根模块：仅引 koanf/v2 轻量核心，彻底移除 viper 与 creasty/defaults
├── config/                         # 核心包（零云 SDK、零 Nacos SDK 依赖）
│   ├── doc.go                      # 包文档与使用范式
│   ├── errors.go                   # 哨兵错误定义（统一 "gox/config: ..." 前缀，禁止双包）
│   ├── interfaces.go               # Provider / Resolver / ScopedResolver / Validatable
│   ├── options.go                  # 全部 Functional Options
│   ├── loader.go                   # 无状态 Loader、Load / LoadContext / Render / RenderRedacted / 泛型 LoadDirectory[T]
│   ├── parser.go                   # YAML 解析器与内置标准库 JSON(UseNumber) 解析器
│   ├── env.go                      # 环境变量映射、CONFIG_* 引导变量过滤与单/双下划线策略
│   ├── resolve.go                  # 全树 ref+<scheme>:// 递归解析、visited 防环、taintedPaths 记录与报错脱敏
│   ├── resolver_builtin.go         # 内置零依赖 Resolver：file(基于 os.Root 白名单加固) / env
│   ├── registry.go                 # 可选环境变量引导装配胶水（仅感知 CONFIG_PROVIDERS / CONFIG_TIMEOUT）
│   └── *_test.go                   # 完整单测矩阵 + Benchmark
│
├── config/provider/nacos/          # [独立子模块] 独立 go.mod，tag: config/provider/nacos/v0.1.0
│   ├── go.mod                      # 零重型 SDK 依赖：基于标准库 net/http 对接 Nacos OpenAPI（只读容器友好）
│   ├── nacos.go                    # Nacos Provider 实现（原生 ctx 超时取消、零磁盘 I/O、RAM/Basic 鉴权）
│   └── nacos_test.go
│
├── config/resolver/alikms/         # [独立子模块] 独立 go.mod，tag: config/resolver/alikms/v0.1.0
│   ├── go.mod                      # require github.com/chinayin/gox + 阿里云 KMS/credentials SDK
│   ├── alikms.go                   # 共享 KMS(kms-20160105) 与专属 KMS(dkms) 分离适配 + ScopedResolver 去重缓存
│   └── alikms_test.go
│
└── config/resolver/vault/          # [未来按需扩展] 独立 go.mod
```

### 2.3 根 `go.mod` 依赖变化（净瘦身）

- **移除**：
  - `github.com/spf13/viper`（及间接依赖 `afero`、`fsnotify`、`locafero`、`cast`、`gotenv`、`go-toml/v2`）
  - `github.com/creasty/defaults`
- **新增（全部为轻量纯 Go 模块）**：
  - `github.com/knadh/koanf/v2`
  - `github.com/knadh/koanf/parsers/yaml`（底层使用 `gopkg.in/yaml.v3`）
  - `github.com/knadh/koanf/providers/file`
  - `github.com/knadh/koanf/providers/rawbytes`
  - `github.com/knadh/koanf/providers/env/v2`
  - `github.com/knadh/koanf/providers/confmap`
- **内置标准库 JSON 解析器**：不额外引入 `koanf/parsers/json`，在 `config/parser.go` 用标准库 `encoding/json` + `dec.UseNumber()` 实现 ~15 行解析器，彻底避免 JSON 大整数（如 Snowflake ID）变成 `float64` 科学计数法失真。

### 2.4 多模块 CI 矩阵策略

- 本地联调独立子模块通过 `.gitignore` 忽略本地临时 `go.work`，不污染根仓。
- GitHub Actions `Test` / `Lint` workflow 增加子模块矩阵，对根模块、`config/provider/nacos`、`config/resolver/alikms` 分别运行 `golangci-lint` 与 `go test -race ./...`。

---

## 3. 公共 API 契约设计（编码级蓝图）

### 3.1 核心正交接口（`config/interfaces.go`）

遵循 YAGNI 原则：**不预埋未实现的 `WatchableProvider`，不保留引发多信源漂移的 `Defaultable`**。

```go
package config

import "context"

// Format 标识配置载荷格式，默认 FormatYAML。
type Format string

const (
	FormatYAML Format = "yaml"
	FormatJSON Format = "json"
)

// Provider 定义可插拔的配置提供者（远端配置中心、内存字节、自定义存储等）。
type Provider interface {
	// Name 返回提供者名称（用于日志与错误上下文，如 "nacos:prod/app.yaml"）。
	Name() string
	// Format 返回原始字节载荷格式（留空默认 FormatYAML）。
	Format() Format
	// Load 拉取完整配置字节；实现必须严格遵守 ctx 超时与取消。
	Load(ctx context.Context) ([]byte, error)
}

// Resolver 定义可插拔的外部引用解析器，对应 URI 语法 ref+<scheme>://<target>。
type Resolver interface {
	// Scheme 返回处理的协议名（小写），如 "file"、"env"、"kms"、"kms-cipher"、"vault"。
	Scheme() string
	// Resolve 根据原始 target 解析真实值；严禁在 error 中回显已解密的明文密钥。
	Resolve(ctx context.Context, target string) (string, error)
}

// ScopedResolver 为可选扩展接口：适用于持有长生命周期客户端（如 KMS Client / STS 凭据），
// 但需要将解析结果缓存严格限定在“单次 LoadContext / Render 生命周期内”的解析器。
// 每次加载开始调用 NewScope() 创建临时作用域（内部用 singleflight 去重），加载结束即随作用域 GC 回收。
type ScopedResolver interface {
	Resolver
	NewScope() Resolver
}

// Validatable 配置反序列化完成后自动执行的业务强校验接口（建议结合 gox/validator）。
type Validatable interface {
	Validate() error
}
```

### 3.2 错误体系（`config/errors.go`）

严格遵循仓库统一前缀 `"gox/config: ..."`（与 `gox/log`、`gox/validator`、`gox/idgen` 一致），**每个阶段只包对应一层哨兵错误，绝不二次误包**：

```go
package config

import "errors"

var (
	// ErrNotFound 目录中未找到任何配置文件
	ErrNotFound = errors.New("gox/config: not found")
	// ErrReadFailed 读取本地文件或拉取远端 Provider 失败
	ErrReadFailed = errors.New("gox/config: read failed")
	// ErrMergeFailed 解析或合并配置层失败（如 YAML/JSON 语法错误）
	ErrMergeFailed = errors.New("gox/config: merge failed")
	// ErrResolveFailed 解析 ref+<scheme>:// 引用失败
	ErrResolveFailed = errors.New("gox/config: resolve reference failed")
	// ErrUnmarshalFailed 反序列化到目标结构体失败（含 WithStrictKeys 检出的未知键）
	ErrUnmarshalFailed = errors.New("gox/config: unmarshal failed")
	// ErrValidationFailed 业务 Validate() 校验失败
	ErrValidationFailed = errors.New("gox/config: validation failed")
	// ErrInvalidTarget 传入的 target 不是非空结构体指针
	ErrInvalidTarget = errors.New("gox/config: target must be a non-nil pointer to struct")
	// ErrProviderNotFound 引导环境变量指定的 Provider 未注册
	ErrProviderNotFound = errors.New("gox/config: provider not registered")
	// ErrResolverNotFound ref+ URI 对应的 scheme 解析器未注册
	ErrResolverNotFound = errors.New("gox/config: resolver not registered")
	// ErrResolveCycle 引用解析存在循环依赖或超出最大跳转深度
	ErrResolveCycle = errors.New("gox/config: reference resolution cycle or depth exceeded")
)
```

### 3.3 `Loader` 与全部 `Option`（`config/options.go` & `config/loader.go`）

**`Loader` 实例完全无状态、不可变、天然并发安全**。通过 `WithEnvBootstrap()` 初始化的远端 `Provider`/`Resolver` 在 `NewLoader`（或内部 `sync.Once`）中实例化并复用底层 Client/凭据链，避免 `LoadDirectory` 批量加载时重复触发 STS 鉴权限流。

```go
// Option 配置加载器选项。
type Option func(*loaderConfig)

// --- 默认层与多文件覆盖 ---

// WithDefaultYAML 注册最低优先级的内嵌默认 YAML 字节（配合 //go:embed defaults.yaml 使用）。
func WithDefaultYAML(data []byte) Option

// WithOptionalFile 允许主配置文件 path 为空或不存在时跳过，不返回 ErrReadFailed。
// 典型场景：配合 WithDefaultYAML（单二进制零文件启动）或远端 Provider（纯 Nacos 启动）。
func WithOptionalFile() Option

// WithOverlayFiles 指定位于主配置文件之后、远端 Provider / .local.yaml 之前的多环境覆盖文件
// （例如按运行环境传入 "config/config.prod.yaml"）；不存在的文件是否忽略由调用方控制或明确存在。
func WithOverlayFiles(paths ...string) Option

// WithoutLocalFile 禁用自动加载同目录 <name>.local.yaml 覆盖文件。
func WithoutLocalFile() Option

// --- 环境变量控制 ---

// WithoutEnv 禁用环境变量覆盖。
func WithoutEnv() Option

// WithEnvPrefix 设置环境变量前缀（推荐显式设置，如 "APP" -> 仅读取 APP_ 开头变量并剥离前缀）。
func WithEnvPrefix(prefix string) Option

// WithEnvDelimiter 设置环境变量层级分隔符。
// 默认 "_"（平滑兼容旧 K8s 部署 SERVER_PORT -> server.port）；
// 新项目强烈推荐设为 "__"（配合仓库 snake_case 规范：APP__DATABASE__MAX_IDLE_CONNS -> database.max_idle_conns）。
func WithEnvDelimiter(sep string) Option

// --- 解码与严格性 ---

// WithStrictKeys 启用严格键校验（mapstructure ErrorUnused: true）。
// 出现目标结构体未定义的拼错键或废弃键时立即返回 ErrUnmarshalFailed。
func WithStrictKeys() Option

// WithTagName 指定反序列化读取的 struct tag，默认 "mapstructure"（兼容现有业务 struct）。
func WithTagName(tag string) Option

// --- 插件化远端源与密钥解析 ---

// WithProvider 显式注入一个或多个覆盖层配置提供者（按传入顺序从低到高合并），推荐用于测试与显式装配。
func WithProvider(providers ...Provider) Option

// WithResolver 显式注入或覆盖指定 scheme 的引用解析器（默认已内置 "file" 与 "env"）。
func WithResolver(resolvers ...Resolver) Option

// WithFileResolverRoots 为内置 ref+file:// 解析器配置允许读取的根目录白名单（基于 Go 1.26 os.Root）。
// 默认白名单为 ["/run/secrets", "/etc/secrets"]，彻底杜绝通过 ref+file:// 任意读取宿主机敏感文件。
// 单元测试或特殊路径可显式传入自定义根目录。
func WithFileResolverRoots(dirs ...string) Option

// WithAllowEnvRef 控制环境变量覆写的值是否允许触发 ref+ 引用展开，默认 false（最小权限安全默认）。
// 仅在确需运维通过容器 Env 注入 ref+kms:// 时显式开启。
func WithAllowEnvRef(allow bool) Option

// WithEnvBootstrap 开启基于引导环境变量（CONFIG_PROVIDERS / CONFIG_TIMEOUT）的自动装配。
// 未设置 CONFIG_PROVIDERS 或值为 "file" 时退化为纯本地模式，本地开发零门槛。
func WithEnvBootstrap() Option

// WithTimeout 设置单次 LoadContext / Render 拉取远端 Provider 与解析 Resolver 的总超时，默认 10s。
func WithTimeout(d time.Duration) Option
```

`Loader` 核心方法集合（极简、无状态、无第三方类型泄漏）：

```go
// NewLoader 创建不可变的配置加载器。
func NewLoader(opts ...Option) *Loader

// Load 便捷加载入口，等价于 LoadContext(context.Background(), path, target)。
func (l *Loader) Load(path string, target any) error

// LoadContext 带上下文加载配置到 target（必须为非空结构体指针），执行全量合并、引用解析、反序列化与校验。
func (l *Loader) LoadContext(ctx context.Context, path string, target any) error

// Render 执行全部配置层合并与 ref+ 密钥解析，返回最终配置树（map[string]any）。
// 供跨语言工具 cfgctl render/exec 直接复用同一内核。
func (l *Loader) Render(ctx context.Context, path string) (map[string]any, error)

// RenderRedacted 返回脱敏后的配置树（自动将所有经 ref+ 解析的字段及命中敏感关键字的字段替换为 "******"），
// 供启动诊断日志、CLI Banner 摘要安全输出，严禁泄露明文密钥。
func (l *Loader) RenderRedacted(ctx context.Context, path string) (map[string]any, error)

// LoadDirectory 泛型目录加载：加载 dir 下全部非 .local 的 .yaml/.yml 文件并返回强类型切片。
// 错误信息附带具体文件路径，同时保留原生哨兵错误链（校验失败不会误命中 ErrReadFailed）。
func LoadDirectory[T any](ctx context.Context, l *Loader, dir string) ([]*T, error)
```

---

## 4. 核心加载管线与精确安全/边界规则

### 4.1 七步无状态执行管线（优先级严格从低到高）

```mermaid
flowchart TD
    S0["单次 LoadContext / Render\n应用默认 10s 超时 + 创建局部 koanf 实例 + 校验 target"] --> S1
    S1["1. 内嵌默认基底\nWithDefaultYAML -> rawbytes.Provider + yaml"] --> S2
    S2["2. 主配置文件\npath -> file.Provider (不存在且开启 WithOptionalFile 则跳过)"] --> S3
    S3["3. 多环境覆盖文件 (可选)\nWithOverlayFiles -> file.Provider"] --> S4
    S4["4. 远端 Provider 覆盖层 (按序)\nWithProvider / CONFIG_PROVIDERS -> rawbytes.Provider"] --> S5
    S5["5. 本地局部覆盖\n<name>.local.yaml (存在即合并; WithoutLocalFile 可关)"] --> S6
    S6["6. 配置层 ref+ 引用解析\n(调用 ScopedResolver.NewScope 创建单次缓存作用域)\n记录 taintedPaths + visited 防环 + 未知 scheme Fail-Fast"] --> S7
    S7["7. 环境变量覆写\n(剔除 CONFIG_* 引导变量; 若 WithAllowEnvRef(true) 则仅对新增 Env 项执行 ref+ 展开)"] --> S8
    S8["8. 强类型反序列化\nkoanf.UnmarshalWithConf (ZeroFields:true, WeaklyTypedInput:false,\nErrorUnused:strictKeys, 显式 DecodeHook)\n报错按 taintedPaths 脱敏"] --> S9
    S9["9. 业务强校验\nValidatable.Validate() (多错汇总 + taintedPaths 脱敏)"]
```

> **为什么把 Step 6（配置层 `ref+`）与 Step 7（Env 覆写）分离？**
> - **默认安全（最小权限）**：配置中心/YAML 中的 `ref+` 正常展开；环境变量默认当作纯字面值覆写，**彻底阻断通过宿主机/容器 Env 注入 `ref+file://` 触发任意文件读取的攻击面**。
> - **按需开放**：当确有运维需要通过 Env 传入 `ref+kms://` 时，显式开启 `WithAllowEnvRef(true)`，仅对环境变量覆写的键再做受控展开（仍受 `file` 白名单和 `taintedPaths` 脱敏保护）。

### 4.2 必须写死的 6 条工程与安全边界

#### 边界 1：`CONFIG_*` 引导变量隔离 + `Render` 无前缀安全保护
- **硬性排除**：任何环境变量读取逻辑一律**跳过以 `CONFIG_` 开头的引导变量**（`CONFIG_PROVIDERS`、`CONFIG_TIMEOUT`、`CONFIG_NACOS_*`、`CONFIG_KMS_*`），防止与业务自身的 `config.timeout` 等字段撞车。
- **消除 `Render` 与 `LoadContext` 语义分裂**：
  - **推荐正途（`WithEnvPrefix("APP")` + `WithEnvDelimiter("__")`）**：仅读取 `APP__` 前缀变量，`LoadContext` 与 `Render` 行为 100% 一致，拼错变量在 `WithStrictKeys()` 下精确报错，同时完整兼容仓库 `.golangci.yaml` 强制要求的 `snake_case` 字段名。
  - **无前缀兼容模式（未设 `WithEnvPrefix`）**：**严禁盲读整个 `os.Environ()`**（否则会把 `PATH`、`HOME`、`KUBERNETES_*` 泄露进 `Render` 产物或打崩 `WithStrictKeys()`）。无前缀模式下，统一规定**仅允许环境变量覆盖基础配置层（YAML / DefaultYAML / Provider）中已存在的叶子路径**（忽略大小写匹配并还原为配置树原大小写）。这同时保证了 `Render` 与 `LoadContext` 行为完全一致、无反射黑魔法、无宿主机环境泄露。

#### 边界 2：`mapstructure/v2` 严格解码配置（踩坑实测结论）
`koanf/v2` 传入自定义 `DecoderConfig` 时，必须手动配全以下 4 项，**严禁偷懒使用 `WeaklyTypedInput: true`**：

```go
dc := &mapstructure.DecoderConfig{
	Result:           target,
	TagName:          tagName,          // 默认 "mapstructure"
	ErrorUnused:      l.cfg.strictKeys, // WithStrictKeys() 开启
	ZeroFields:       true,             // 必须 true：防止复用非零结构体时切片/字段残留脏数据
	WeaklyTypedInput: false,            // 必须 false：规避 -1 溢出为 MaxUint64、{} 转切片、bool 转 "1" 等隐蔽退化
	DecodeHook: mapstructure.ComposeDecodeHookFunc(
		mapstructure.StringToTimeDurationHookFunc(),
		mapstructure.StringToSliceHookFunc(","),
		mapstructure.TextUnmarshallerHookFunc(), // 支持 netip.Addr、time.Time、slog.Level、idgen.ID 等
		stringToBasicScalarHookFunc(),           // 仅将 Env 传入的合法字符串标量严格转为 int/uint/float/bool（拒绝负数转 uint、拒绝 "" 静默转 0）
	),
}
```

#### 边界 3：零值、`nil` 与空 map 合并语义
- **零值覆盖**：覆盖文件或环境变量显式设置 `0` / `false` / `""`（字符串字段），准确覆盖父层非零值；对于数值、`bool`、`time.Duration` 字段，Env 设为 `""` 视为非法格式直接返回 `ErrUnmarshalFailed`（不静默转 0）。
- **YAML `null` / 空块防护**：YAML 写 `server:`（空块）或 `server: null` 时解析为 `nil`，为防误抹平父层整棵子树，合并前剔除值为 `nil` 的非叶子覆盖节点（仅当父层对应键为 map 时保留父层，显式清空需写具体字段值）。
- **动态 `map` 大小写保真**：`koanf/v2` 原生保留动态 map 所有 key 原始大小写（如 `X-Api-Key`、`V1`），彻底根治 `viper#373`。
- **`map` 深合并 vs `slice` 整表替换**：基准默认层不得给动态业务 `map` 放示例假键；列表元素内嵌密钥优先用 `ref+kms://` 避免整表抄写。

#### 边界 4：`ref+<scheme>://` 语法规范（严格遵循 RFC 3986）
- **核心切分规则**：仅当字符串值以 `ref+` 开头且包含 `://` 时触发解析；核心层**只用 `strings.Cut(val[4:], "://")` 切分 `scheme` 与原始 `target`，严禁统一调用 `url.Parse` 或 `url.QueryUnescape`**（防止破坏 `ref+kms-cipher://` 中 Base64 的 `+`/`/`/`=`）。
- **标准 URI 语法表**：

| Scheme | 标准语法 | 说明 |
|---|---|---|
| `ref+file://` | `ref+file:///run/secrets/privkey.pem[?raw=true]` | 内置零依赖。默认 `TrimRight("\r\n")`，`?raw=true` 保留原始换行；受 `os.Root` 白名单 + 常规文件校验 + 1 MiB 上限保护 |
| `ref+env://` | `ref+env://MOCK_STARROCKS_DSN` | 内置零依赖。读指定环境变量（拒绝读 `CONFIG_*` 引导变量），缺失即 Fail-Fast |
| `ref+kms://` | `ref+kms://<secret-name>[?version=<stage>][#<json-key>]` | `config/resolver/alikms` 子模块。**`?version` 必须在 `#json-key` 之前**（符合 RFC 3986）；JSON 解析强制 `UseNumber()`，非标量或键缺失 Fail-Fast |
| `ref+kms-cipher://` | `ref+kms-cipher://<base64-ciphertext>` | `config/resolver/alikms` 子模块（共享 KMS 对称解密）；直接接收原始 Base64，不经 URL 转义 |

- **环检测与跳转限制**：维护当前路径的 `visited map[string]struct{}` 集合，命中重复引用立刻返回 `ErrResolveCycle`；最大允许跳转深度 `maxResolveDepth = 2`（例如 `ref+env://REF` → `ref+kms://...` 一跳即止），防止无限链式绕过。

#### 边界 5：`file` Resolver 沙箱加固（Go 1.26 `os.Root`）
- 使用 Go 1.26 标准库 `os.OpenRoot(rootDir)` 校验目标路径必须落入白名单目录之一（默认 `["/run/secrets", "/etc/secrets"]`），内核级阻断 `../` 目录穿越与符号链接逃逸。
- 打开后调用 `f.Stat()` 校验 `info.Mode().IsRegular()`（拒绝 `/dev/urandom`、`/dev/zero`、FIFO 管道、目录）。
- 使用 `io.LimitReader(f, maxSecretBytes+1)`（`maxSecretBytes = 1 << 20`，即 1 MiB），超出直接返回 `ErrResolveFailed`，杜绝 OOM。

#### 边界 6：`taintedPaths` 报错脱敏（防 `mapstructure`/校验回显明文）
- `resolve.go` 展开任意 `ref+` 字段时，将规范化路径（如 `sink.providers[0].options.dsn`、`wecom.corpsecret`）写入当次加载的 `taintedPaths` 集合，并记录所有解析出的明文指纹。
- 当 Step 8（`mapstructure` 解码）或 Step 9（`Validate()` 校验）返回错误时，先经过统一 `sanitizeError(err, taintedPaths)`：
  - 若错误命中 `taintedPaths` 或意外包含明文值片段，**剥离原始值只保留字段路径与错误原因**，确保启动日志绝不泄露任何密钥明文。
- `RenderRedacted(ctx, path)` 复用同一份 `taintedPaths` + 敏感关键字表（`token`/`password`/`passwd`/`secret`/`key`/`auth`/`credential`/`dsn`），输出可安全打印的诊断视图。

---

## 5. 独立插件子模块详细设计

### 5.1 统一引导环境变量契约（`WithEnvBootstrap()`）

核心 `config` 包只感知通用的 `CONFIG_PROVIDERS` 与 `CONFIG_TIMEOUT`，**各子模块自身环境变量完全自闭在对应子模块内**（核心包零云厂商耦合）：

| 所属模块 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `config` 核心 | `CONFIG_PROVIDERS` | `file` | 逗号分隔的覆盖提供者链，如 `file`、`nacos`、`nacos,file` |
| `config` 核心 | `CONFIG_TIMEOUT` | `10s` | 远端拉取与解析总超时 |
| `config/provider/nacos` | `CONFIG_NACOS_ADDR` | 空 | Nacos HTTP 地址列表（逗号分隔，如 `http://mse-xxx.nacos.aliyuncs.com:8848`） |
| `config/provider/nacos` | `CONFIG_NACOS_NAMESPACE` | 空 | Nacos Namespace ID |
| `config/provider/nacos` | `CONFIG_NACOS_GROUP` | `DEFAULT_GROUP` | Nacos Group |
| `config/provider/nacos` | `CONFIG_NACOS_DATAID` | 空 | Nacos DataID |
| `config/provider/nacos` | `CONFIG_NACOS_FORMAT` | `yaml` | `yaml` / `json` |
| `config/provider/nacos` | `CONFIG_NACOS_AUTH_MODE` | `auto` | `auto`（优先 RAM/STS 签名）/ `basic` / `none` |
| `config/provider/nacos` | `CONFIG_NACOS_USERNAME` / `PASSWORD` | 空 | 仅 `basic` 模式 |
| `config/resolver/alikms` | `CONFIG_KMS_MODE` | `shared` | `shared`（共享 KMS OpenAPI）/ `dedicated`（专属 KMS 3.0 mTLS） |
| `config/resolver/alikms` | `CONFIG_KMS_REGION` | 空 | 阿里云区域（如 `cn-hangzhou`） |
| `config/resolver/alikms` | `CONFIG_KMS_ENDPOINT` | 空 | KMS VPC Endpoint |
| `config/resolver/alikms` | `CONFIG_KMS_CLIENT_KEY_FILE` / `PASSWORD` / `CA_FILE` | 空 | 仅 `dedicated` 专属 KMS mTLS 模式使用 |

### 5.2 `config/provider/nacos`：标准库 `net/http` 直连 Nacos OpenAPI（架构升级）

**为什么放弃在冷路径单次拉取中引入 `nacos-sdk-go/v2`？**
- `nacos-sdk-go/v2` 在不可达时存在 `CloseClient()` 阻塞与后台 goroutine 泄漏已知缺陷（`#912`）；
- 强制写本地 `CacheDir`/`LogDir`，在 K8s `readOnlyRootFilesystem: true` 且未挂 `/tmp` 时直接崩溃；
- 引入数十个间接依赖与十余 MB 二进制体积。

**最终方案**：
- `config/provider/nacos` 直接基于 Go 标准库 `net/http` 对接 Nacos v1/v2 OpenAPI（约 150 行核心代码）：
  - **100% 绑定 `ctx` 超时与取消**，支持多地址故障转移与有限指数退避重试；
  - **零磁盘 I/O**（彻底免疫 distroless 只读根文件系统，无缓存目录、无脏快照回退风险）；
  - **零常驻后台 goroutine**，拉取完毕即释放，零内存/连接泄漏；
  - 支持 `none`、Nacos `basic`（`/nacos/v1/auth/login` 换取临时 `accessToken`）以及阿里云 MSE RAM/STS 签名鉴权。

### 5.3 `config/resolver/alikms`：`ScopedResolver` + 双 KMS 模式清晰分离

- **双模式明确分离（不混淆 SDK 能力边界）**：
  - `shared` 模式（默认）：使用 `alibabacloud-go/kms-20160105/v3` + `credentials-go` 默认凭据链（自动覆盖 **ACK RRSA** → **ECS 实例 RAM Role** → 本地 `~/.aliyun`/Env），同时支持 `ref+kms://`（凭据管家）与 `ref+kms-cipher://`（对称解密）。
  - `dedicated` 模式（专属 KMS 3.0）：使用 `alibabacloud-dkms-gcs-go-sdk` 走 mTLS ClientKey 凭据，支持 `ref+kms://`（凭据管家）；若在专属 KMS 使用密文解密，语法扩展为 `ref+kms-cipher://<key-id>/<base64-ciphertext>` 或明确在启动校验时给出提示。
- **实现 `ScopedResolver` 接口**：
  - `alikms.Resolver` 实例本身长期复用单一 KMS Client 与 `credentials-go`（自动复用 STS Token 缓存，杜绝 `LoadDirectory` 批量加载打爆 STS 限流）。
  - 每次 `LoadContext` / `Render` 调用 `NewScope()` 创建仅存活于本次加载的轻量作用域，内部通过 `singleflight.Group` + `map` 按 `(secretName, versionStage)` 去重，将指向同一 Secret 的 N 个字段引用合并为 **1 次 KMS RPC**；加载结束即 GC 释放，不留陈旧密钥。
- **超时、退避与错误脱敏**：
  - 从 `ctx.Deadline()` 计算剩余毫秒写入 Tea `RuntimeOptions{ConnectTimeout, ReadTimeout}`；
  - 对 `Throttling` / HTTP 5xx 做受 `ctx` 约束的指数退避重试（最多 3 次）；
  - 捕获 `*tea.SDKError` 时只提取 `Code`、`RequestId` 与脱敏摘要，严禁透传原始响应 `Data`。

---

## 6. 业务落地范式与跨语言协同

### 6.1 容器化微服务（默认推荐）

```go
loader := config.NewLoader(
	config.WithEnvPrefix("APP"),
	config.WithEnvDelimiter("__"),
	config.WithStrictKeys(),
	config.WithEnvBootstrap(), // 未设 CONFIG_PROVIDERS 时纯本地加载
)

var cfg AppConfig
if err := loader.LoadContext(ctx, configPath, &cfg); err != nil {
	return nil, err
}
```

### 6.2 单二进制零文件启动 CLI

```go
//go:embed defaults.yaml
var defaultYAML []byte

loader := config.NewLoader(
	config.WithDefaultYAML(defaultYAML),
	config.WithOptionalFile(),
	config.WithEnvPrefix("MYCLI"),
	config.WithEnvDelimiter("__"),
	config.WithStrictKeys(),
)
```

### 6.3 独立跨语言工具 `cfgctl`

独立仓库维护 `cfgctl`，直接复用 `config.Loader.Render(ctx, basePath)` 渲染 YAML / JSON / `.env`（原子写 `0600` 至内存盘），服务 Node.js / Python / Docker Compose / K8s InitContainer；同时通过 `RenderRedacted` 输出安全的启动摘要。

---

## 7. 从旧版 `gox/config`（`v1.0.0` / Viper）迁移对照表

| 旧版 `v1.0.0` 用法 | `v1.x` 新版用法（`koanf/v2`） | 说明 |
|---|---|---|
| `loader.GetViper().UnmarshalExact(&cfg)` | `config.NewLoader(config.WithStrictKeys())` | 严格键校验内置为一等公民，彻底移除 `GetViper()` |
| struct `default:"..."` tag / `Defaultable` | `config/config.yaml` 或 `WithDefaultYAML(defaultYAML)` | 严格单一信源，消除漂移与 `Render` 语义分裂 |
| `loader.Load(path, &cfg)` | 保留 `Load(path, &cfg)`，推荐 `LoadContext(ctx, path, &cfg)` | 支持远端拉取超时与取消 |
| `loader.LoadDirectory(dir, &Cfg{})` (`[]any`) | `config.LoadDirectory[Cfg](ctx, loader, dir)` (`[]*Cfg`) | Go 1.26 泛型，消除类型断言与错误双包 |
| `loader.GetString("a.b")` | 使用反序列化后的强类型 `cfg.A.B`（动态树用 `Render`/`RenderRedacted`） | `Loader` 彻底无状态、并发安全 |
| 仅支持 `_`、禁止 YAML 下划线键 | 默认 `_` 兼容旧部署；推荐 `WithEnvPrefix` + `WithEnvDelimiter("__")` | 全面对齐 `.golangci.yaml` 的 `snake_case` 规范 |

---

## 8. 测试矩阵、Benchmark 与分批施工 PR 拆分

### 8.1 必须覆盖的 12 类单测与基准测试

1. **分层优先级**：`DefaultYAML < BaseFile < OverlayFiles < Provider1 < Provider2 < LocalFile < Env`。
2. **零值与 `null` 边界**：`0`/`false`/`""` 覆盖非零默认值；YAML `null` 空块不误删父层 map；`ZeroFields: true` 复用非零结构体不残留脏字段。
3. **严格类型安全**：验证 `WeaklyTypedInput: false` 拒绝 `-1` 转 `uint`、拒绝 `{}` 转切片、拒绝 `""` 静默转 `int`/`time.Duration`；验证 `time.Duration`、`netip.Addr`、`idgen.ID` 正常解码。
4. **动态 map 大小写保真**：含大写 key（`X-Api-Key`、`V1`）经合并、解析、反序列化原样保留。
5. **环境变量与安全隔离**：`CONFIG_*` 引导变量永不污染业务配置；`Render` 无前缀模式不泄露 `PATH`/`HOME`；`WithEnvPrefix` + `WithEnvDelimiter("__")` 正确映射 `snake_case` 且拼错键在 `WithStrictKeys()` 下精确报错。
6. **严格键校验**：顶层、嵌套 struct、切片内 struct 拼错键均返回 `ErrUnmarshalFailed`；自由 `map[string]any` 不误报。
7. **并发无状态**：同一 `Loader` 多 goroutine 并发 `LoadContext` 不同文件（`-race` 零竞态、互不串数据）。
8. **`ref+` 安全与边界**：`os.Root` 拦截 `../` 与软链逃逸；拒绝目录/超大文件（>1MiB）；`ref+kms://<secret>?version=ACSCurrent#key` RFC 3986 顺序正确；`ref+kms-cipher://` 含 `+`/`/`/`=` 不被破坏；`visited` 环检测在第 2 跳即报 `ErrResolveCycle`；默认 `WithAllowEnvRef(false)` 拦截 Env 注入 `ref+file://`。
9. **报错与诊断脱敏**：故意让 `ref+kms://` 明文落入 `int` 字段触发 `mapstructure` 报错，断言 `err.Error()` **绝对不包含明文密钥**；校验 `RenderRedacted` 遮蔽全部 `taintedPaths` 与敏感键。
10. **`ScopedResolver` 去重**：10 个字段引用同一 Secret，断言底层 KMS mock 仅被调用 **1 次**，且两次独立 `LoadContext` 之间不复用陈旧缓存。
11. **超时与错误链**：慢速 mock Provider/Resolver 在 `WithTimeout(50ms)` 下及时返回且无 goroutine 泄漏；`LoadDirectory[T]` 校验失败只命中 `ErrValidationFailed`，不命中 `ErrReadFailed`。
12. **Benchmark 对比**：实测新 `koanf/v2` 与旧 `viper` 的启动加载耗时、内存分配及编译体积差异。

### 8.2 分批施工 PR 拆分（全部合入 `v1.x`）

| 批次 | 分支 / PR 目标 | 交付内容 |
|---|---|---|
| **PR-A** | `feat/v1-config-koanf-core` → `v1.x` | 彻底移除 `viper`、`creasty/defaults`、`Defaultable`、`GetViper()`；落地 `koanf/v2` 无状态 `Loader`、`WithDefaultYAML`/`WithOptionalFile`/`WithOverlayFiles`/`WithStrictKeys`/`WithEnvDelimiter`、内置 JSON(`UseNumber`) 解析器、泛型 `LoadDirectory[T]`、`Render`/`RenderRedacted`、全量单测与 Benchmark；同步 `config/README*.md` 并删除旧草稿 `docs/CONFIG_DEFAULTS_DESIGN.md`。 |
| **PR-B** | `feat/v1-config-resolver-pipeline` → `v1.x` | 落地 `Provider` / `Resolver` / `ScopedResolver` 接口、`WithProvider`/`WithResolver`/`WithFileResolverRoots`/`WithAllowEnvRef`/`WithEnvBootstrap`/`WithTimeout`、全树 `ref+` 解析、`visited` 防环、`taintedPaths` 报错脱敏、内置 `file`(`os.Root`) & `env` Resolver 及完整安全单测。 |
| **PR-C** | `feat/v1-config-drivers` → `v1.x` | 落地独立子模块 `config/provider/nacos`（标准库 `net/http` 对接 OpenAPI、零磁盘 I/O）与 `config/resolver/alikms`（共享/专属双模式、`ScopedResolver` + `singleflight` 去重、超时退避与错误脱敏）及多模块 CI 矩阵。 |
