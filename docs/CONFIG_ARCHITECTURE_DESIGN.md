# `gox/config` v1.x 独立配置架构设计方案（基于 `koanf/v2`）

> **状态**：待评审（评审拍板后进入 `v1.x` 分批编码落地）
> **目标模块**：`github.com/chinayin/gox/config` 及独立扩展子模块 `config/source/*`、`config/resolver/*`
> **前置架构约束**：遵循 [docs/ARCHITECTURE.md](./ARCHITECTURE.md) 的四条架构边界（薄层封装、根模块零云 SDK 依赖、重驱动独立 `go.mod`、冷路径确定性与 Fail-Fast）。

---

## 1. 概述与重构目标

### 1.1 为什么在 `v1.x` 彻底重构而不是在 Viper 上继续打补丁

旧版 `gox/config`（`v1.0.0`）基于 `spf13/viper` + `creasty/defaults`，在多个生产服务及远端配置/密钥分发演进中暴露出四类根因级障碍：

1. **环境变量盲区（`viper#761`）**：`AutomaticEnv()` 仅对已知键生效，迫使业务在 `config.yaml` 维护大量“禁止删除”的空占位键。
2. **强制全键小写（`viper#373`）**：`AllSettings()` 强制将所有 map key 转为小写，破坏动态 map（如 HTTP Headers、路由表、带大小写字符的业务键），且直接阻碍 `ref+` 递归解析。
3. **单体状态污染与下划线冲突**：`Loader` 复用同一 `*viper.Viper` 导致跨次加载串数据；`SetEnvKeyReplacer(".", "_")` 导致 YAML 键被迫禁止 `snake_case`，与团队 JSON/Protobuf 风格割裂；传递依赖近 10 个包，频繁触发安全扫描 CVE。
4. **默认值多信源漂移**：`creasty/defaults` 的 struct `default` tag 与仓库 `config.yaml` 长期并存且不互通，极易漂移。

**`v1.x` 架构定位**：不背历史技术债务，**完全移除 `spf13/viper`、`creasty/defaults` 与逃生舱 `GetViper()`**，基于 **`knadh/koanf/v2`** 构建 `gox` 完全独立、可插拔、生产级的新一代配置内核。

### 1.2 融合的高星社区设计模式

本方案综合了 Go 生态四个经过大规模生产验证的设计范式，只取最薄、最稳的核心抽象：

| 参考项目 | 吸收的核心思想 | 在 `gox/config` 中的落点 |
|---|---|---|
| **`knadh/koanf/v2`** | Provider / Parser 正交解耦、保留动态 map 大小写、轻量模块化、原生 `mapstructure/v2` | 底层配置树合并、YAML/Env/File/RawBytes 加载与严格反序列化内核 |
| **`go-kratos/kratos/v2/config`** | 极简 `Source` 数据源抽象、Functional Options 显式注入 | 远端配置源接口 `Source`（与未来可选 `WatchableSource`） |
| **`opentelemetry-collector/confmap`** | 确定性多层合并管线、清晰错误上下文定位、防环保护 | 单次无状态 7 步加载管道、错误分类不双包、递归深度上限保护 |
| **`helmfile/vals`** | `ref+<scheme>://` 标准化密钥引用 URI 协议 | 统一密钥解析层 `Resolver`（内置 `file`/`env`，子模块扩展 `kms`/`kms-cipher`/`vault`） |

### 1.3 四个核心设计目标

1. **零债务薄封装**：对外只暴露 `gox/config` 自身契约，不泄漏 `*koanf.Koanf` 或任何第三方库类型。
2. **单一信源与全场景覆盖**：同时无缝支持“容器化模式（基准 `config.yaml` + `.local.yaml` + Env）”与“单二进制零文件启动模式（`//go:embed defaults.yaml` + 可选外部覆盖文件）”。
3. **全环境、跨语言同源**：本地离线、Docker Compose、ECS/虚拟机、K8s（ESO / ACK Secret Manager / CSI Driver 挂盘或进程内直连）共享同一套 YAML + `ref+` 协议；通过暴露 `Render()` 使未来独立仓库的跨语言工具 `cfgctl` 直接复用同一内核。
4. **稳定、安全、零泄漏**：无状态并发安全、全量键严格校验（Fail-Fast）、远端拉取强超时（默认 `10s`）、同 Secret 单次加载批量去重缓存、严禁明文密钥落日志或 Banner。

---

## 2. 模块拓扑与多 `go.mod` 依赖治理

### 2.1 目录与子模块划分

```text
github.com/chinayin/gox/
├── go.mod                          # 根模块：仅引 koanf/v2 轻量核心，彻底移除 viper 与 creasty/defaults
├── config/                         # 核心包（零云 SDK、零 Nacos SDK 依赖）
│   ├── doc.go                      # 包文档与使用范式
│   ├── errors.go                   # 哨兵错误定义（分层清晰，禁止双包）
│   ├── interfaces.go               # Source / WatchableSource / Resolver / Validatable / Defaultable
│   ├── options.go                  # 全部 Functional Options
│   ├── loader.go                   # 无状态 Loader、Load / LoadContext / Render / 泛型 LoadDirectory[T]
│   ├── env.go                      # 环境变量映射与单/双下划线解析策略
│   ├── resolve.go                  # 全树 ref+<scheme>:// 递归解析、防环与单次去重缓存
│   ├── resolver_builtin.go         # 内置零依赖 Resolver：file / env
│   ├── registry.go                 # 可选环境变量引导装配胶水（CONFIG_SOURCE / CONFIG_KMS_*）
│   └── *_test.go                   # 完整单测矩阵 + Benchmark
│
├── config/source/nacos/            # [独立子模块] 独立 go.mod，tag: config/source/nacos/v0.1.0
│   ├── go.mod                      # require github.com/chinayin/gox + nacos-sdk-go/v2
│   ├── nacos.go                    # Nacos Source 实现（含 distroless /tmp 适配、RAM/Basic 鉴权）
│   └── nacos_test.go
│
├── config/resolver/alikms/         # [独立子模块] 独立 go.mod，tag: config/resolver/alikms/v0.1.0
│   ├── go.mod                      # require github.com/chinayin/gox + 阿里云 KMS/credentials SDK
│   ├── alikms.go                   # kms (Secrets Manager) 与 kms-cipher (Decrypt) 双 scheme 实现
│   └── alikms_test.go
│
└── config/resolver/vault/          # [未来按需扩展] 独立 go.mod
```

### 2.2 根 `go.mod` 依赖变化（净瘦身）

- **移除**：
  - `github.com/spf13/viper`（及间接依赖 `afero`、`fsnotify`、`locafero`、`cast`、`gotenv`、`go-toml/v2`）
  - `github.com/creasty/defaults`
- **新增（全部为轻量纯 Go 模块）**：
  - `github.com/knadh/koanf/v2`
  - `github.com/knadh/koanf/parsers/yaml`
  - `github.com/knadh/koanf/providers/file`
  - `github.com/knadh/koanf/providers/rawbytes`
  - `github.com/knadh/koanf/providers/env/v2`
  - `github.com/knadh/koanf/providers/confmap`
  - （复用了仓库已在用的 `github.com/go-viper/mapstructure/v2` 与 `go.yaml.in/yaml/v3`）

### 2.3 本地多模块开发与 CI 策略

- 本地联调独立子模块时，通过 `.gitignore` 忽略本地临时 `go.work`（或仅在子模块发布前使用 `replace` 验证），避免根模块污染。
- GitHub Actions `Test` / `Lint` workflow 增加矩阵路径，自动对根模块与 `config/source/*`、`config/resolver/*` 分别跑 `golangci-lint` 和 `go test -race ./...`。

---

## 3. 公共 API 契约设计（编码级蓝图）

### 3.1 核心正交接口（`config/interfaces.go`）

```go
package config

import "context"

// Format 标识配置源载荷格式，默认 FormatYAML。
type Format string

const (
	FormatYAML Format = "yaml"
	FormatJSON Format = "json"
)

// Source 定义可插拔的配置数据源（远端配置中心、内存字节、自定义存储等）。
type Source interface {
	// Name 返回数据源名称（用于日志与错误上下文，如 "nacos:prod/app.yaml"）。
	Name() string
	// Format 返回原始字节载荷格式（默认 FormatYAML）。
	Format() Format
	// Load 拉取完整配置字节；实现必须遵守 ctx 超时与取消。
	Load(ctx context.Context) ([]byte, error)
}

// WatchableSource 为可选热更新扩展接口（按需实现，启动期加载不强依赖）。
type WatchableSource interface {
	Source
	Watch(ctx context.Context, onChange func([]byte)) error
}

// Resolver 定义可插拔的密钥/外部值引用解析器，对应 URI 语法 ref+<scheme>://<target>。
type Resolver interface {
	// Scheme 返回处理的协议名（小写），如 "file"、"env"、"kms"、"kms-cipher"、"vault"。
	Scheme() string
	// Resolve 根据 target 解析真实值；禁止在 error 中回显已解密的明文密钥。
	Resolve(ctx context.Context, target string) (string, error)
}

// Defaultable 允许配置结构体通过代码提供默认键值（与 WithDefaultYAML 互斥择一，推荐单一信源）。
type Defaultable interface {
	SetDefaults(set func(key string, value any))
}

// Validatable 配置反序列化完成后自动执行的业务强校验接口（建议结合 gox/validator）。
type Validatable interface {
	Validate() error
}
```

### 3.2 错误体系（`config/errors.go`）

严格遵循团队规范 `"config: description"`，**每个阶段只包对应的一层哨兵错误**，杜绝旧版 `LoadDirectory` 将校验错误二次包装为 `ErrReadFailed` 的问题：

```go
package config

import "errors"

var (
	// ErrNotFound 目录中未找到任何配置文件，或目标配置项缺失
	ErrNotFound = errors.New("config: not found")
	// ErrReadFailed 读取本地文件或拉取远端 Source 失败
	ErrReadFailed = errors.New("config: read failed")
	// ErrMergeFailed 解析或合并配置层失败（如 YAML 语法错误）
	ErrMergeFailed = errors.New("config: merge failed")
	// ErrResolveFailed 解析 ref+<scheme>:// 密钥引用失败
	ErrResolveFailed = errors.New("config: resolve reference failed")
	// ErrUnmarshalFailed 反序列化到目标结构体失败（含 WithStrictKeys 检出的未知键）
	ErrUnmarshalFailed = errors.New("config: unmarshal failed")
	// ErrValidationFailed 业务 Validate() 校验失败
	ErrValidationFailed = errors.New("config: validation failed")
	// ErrInvalidTarget 传入的 target 不是非空结构体指针
	ErrInvalidTarget = errors.New("config: target must be a non-nil pointer to struct")
	// ErrSourceNotFound CONFIG_SOURCE 指定的源未注册
	ErrSourceNotFound = errors.New("config: source not registered")
	// ErrResolverNotFound ref+ URI 对应的 scheme 解析器未注册
	ErrResolverNotFound = errors.New("config: resolver not registered")
	// ErrResolveCycle 密钥引用存在循环嵌套或超过最大解析深度
	ErrResolveCycle = errors.New("config: reference resolution depth exceeded")
)
```

### 3.3 `Loader` 与全部 `Option`（`config/options.go` & `config/loader.go`）

**关键变化：`Loader` 实例完全无状态、不可变、天然并发安全**。所有配置状态只在单次 `LoadContext` / `Render` 的局部 `*koanf.Koanf` 生命周期内存在，加载结束即释放。

```go
// Option 配置加载器选项。
type Option func(*loaderConfig)

// --- 默认层与文件行为 ---

// WithDefaultYAML 注册最低优先级的内嵌默认 YAML 字节（配合 //go:embed defaults.yaml 使用）。
func WithDefaultYAML(data []byte) Option

// WithOptionalFile 允许主配置文件 path 为空或文件不存在时跳过，不返回 ErrReadFailed。
// 典型场景：配合 WithDefaultYAML（零文件启动）或远端 Source（纯 Nacos 启动）。
func WithOptionalFile() Option

// WithoutLocalFile 禁用自动加载同目录 <name>.local.yaml 覆盖文件。
func WithoutLocalFile() Option

// --- 环境变量控制 ---

// WithoutEnv 禁用环境变量覆盖。
func WithoutEnv() Option

// WithEnvPrefix 设置环境变量前缀（如 "APP" -> 仅读取 APP_ 开头变量并剥离前缀）。
func WithEnvPrefix(prefix string) Option

// WithEnvDelimiter 设置环境变量层级分隔符。
// 默认 "_"（兼容现有 SERVER_PORT -> server.port）；
// 设为 "__" 时支持 YAML/struct 中的 snake_case 键名（如 DATABASE__MAX_IDLE_CONNS -> database.max_idle_conns）。
func WithEnvDelimiter(sep string) Option

// --- 解码与严格性 ---

// WithStrictKeys 启用严格键校验（mapstructure ErrorUnused: true）。
// 配置文件中出现目标结构体未定义的拼错键或废弃键时立即返回 ErrUnmarshalFailed。
func WithStrictKeys() Option

// WithTagName 指定反序列化读取的 struct tag，默认 "mapstructure"（兼容现有业务 struct）。
func WithTagName(tag string) Option

// --- 插件化远端源与密钥解析 ---

// WithSource 显式注入一个或多个覆盖层配置源（按传入顺序从低到高合并），推荐用于测试与显式装配。
func WithSource(sources ...Source) Option

// WithResolver 显式注入或覆盖指定 scheme 的密钥解析器（默认已内置 "file" 与 "env"）。
func WithResolver(resolvers ...Resolver) Option

// WithEnvBootstrap 开启基于引导环境变量（CONFIG_SOURCE / CONFIG_NACOS_* / CONFIG_KMS_*）的自动装配。
// 未设置 CONFIG_SOURCE 或值为 "file" 时退化为纯本地模式，本地开发零门槛。
func WithEnvBootstrap() Option

// WithTimeout 设置单次 LoadContext 拉取远端 Source 与解析 Resolver 的总超时，默认 10s。
func WithTimeout(d time.Duration) Option
```

`Loader` 核心方法集合（极简、无第三方类型泄漏）：

```go
// NewLoader 创建不可变的配置加载器。
func NewLoader(opts ...Option) *Loader

// Load 便捷加载入口，等价于 LoadContext(context.Background(), path, target)。
func (l *Loader) Load(path string, target any) error

// LoadContext 带上下文加载配置到 target（必须为非空结构体指针），执行全量合并、密钥解析、反序列化与校验。
func (l *Loader) LoadContext(ctx context.Context, path string, target any) error

// Render 执行全部配置层合并与 ref+ 密钥解析，返回最终配置树（map[string]any）。
// 供跨语言工具 cfgctl render/exec 或调试导出直接复用同一内核。
func (l *Loader) Render(ctx context.Context, path string) (map[string]any, error)

// LoadDirectory 泛型目录加载：加载 dir 下全部非 .local 的 .yaml/.yml 文件并返回强类型切片。
func LoadDirectory[T any](ctx context.Context, l *Loader, dir string) ([]*T, error)
```

> **关于废弃旧 `Loader.Get*` / `Loader.GetViper()` 的决策说明**：
> 团队 `gox-code-rules` 已明确要求所有配置通过强类型 struct 加载并依赖注入，禁止到处 `GetString("a.b")` 散落魔术键。去掉 `Loader` 上的有状态 `Get*` 和 `GetViper()` 后，`Loader` 彻底变成无状态纯函数式管道，既消除并发竞态与状态污染，又彻底斩断对底层库的暴露。若需要动态树访问（如 `cfgctl`），统一走 `Render(ctx, path)`。

---

## 4. 核心加载管线与精确合并规则

### 4.1 七步无状态执行管线（优先级严格从低到高）

```mermaid
flowchart TD
    S0["单次 LoadContext(ctx, path, target)\n应用默认 10s 超时 + 校验 target 非空指针"] --> S1
    S1["1. 内嵌默认基底\nWithDefaultYAML -> rawbytes.Provider + yaml"] --> S2
    S2["2. 代码默认值 (可选)\nDefaultable.SetDefaults -> confmap.Provider"] --> S3
    S3["3. 主配置文件\npath -> file.Provider + yaml\n(不存在且开启 WithOptionalFile 则跳过)"] --> S4
    S4["4. 远端覆盖源 (按序)\nSources / CONFIG_SOURCE -> rawbytes.Provider"] --> S5
    S5["5. 本地局部覆盖\n<name>.local.yaml (存在即合并; WithoutLocalFile 可关)"] --> S6
    S6["6. 环境变量覆写\nenv/v2.Provider (大小写对齐 + 单/双下划线映射)"] --> S7
    S7["7. 全树统一 ref+ 密钥解析\n递归扫描 map/slice/string\n单次加载去重缓存 + 防环深度<=5 + 未知scheme Fail-Fast"] --> S8
    S8["8. 强类型反序列化\nkoanf.UnmarshalWithConf (mapstructure/v2)\n支持 ErrorUnused(WithStrictKeys) / Duration / 零值"] --> S9
    S9["9. 业务强校验\nValidatable.Validate()"]
```

> **重要修正（对比早期草案）**：
> `ref+` 解析必须在 **Step 6（环境变量覆写）之后** 执行！这样即使运维临时通过容器环境变量传入 `DATABASE_DSN=ref+kms://prod/app#dsn` 或 `WECOM_SECRET=ref+file:///run/secrets/corpsecret`，也能被统一展开，不再出现“YAML 里 `ref+` 生效、Env 里 `ref+` 原样透传”的割裂。

### 4.2 必须写死的 5 条核心边界语义

#### 边界 1：动态 `map` 大小写保真（彻底终结 `viper#373`）
- `koanf/v2` 原生保留 YAML / JSON / `confmap` 中的所有键原始大小写。
- 例如 `headers: { "X-Api-Key": "ref+kms://prod/app#key" }` 或 `wecom.privatekeys: { "V1": "..." }` 经过全管线合并、密钥解析和反序列化后，map key **原样保留大小写**。

#### 边界 2：环境变量映射与 `snake_case` 兼容（核心算法）
针对不同项目需求，提供两种确定性模式，且**均彻底解决 `viper#761`（无需在 YAML 中留空键占位）**：

1. **默认模式（`delimiter = "_"`，平滑兼容现有 K8s/Docker 部署）**：
   - 扫描环境变量（如配了 `WithEnvPrefix("APP")`，仅处理 `APP_` 前缀并剥离；未配前缀时，**安全护栏**：仅合并与目标配置树/结构体路径匹配的环境变量，避免把 `PATH`、`HOME`、`KUBERNETES_SERVICE_HOST` 等上百个系统无关变量塞进 `koanf` 触发 `WithStrictKeys()` 误报！）。
   - **关键细节（必看！）**：很多人直接把 `env/v2.Provider("", ".", ...)` 配在无前缀场景，一旦叠加 `WithStrictKeys()`，进程自带的 `HOME`、`USER`、`PWD` 就会直接让 `ErrorUnused: true` 报错！
   - **精确解法**：
     - 在 `LoadContext(ctx, path, target)` 中，通过一次轻量反射（仅扫描 `target` struct 类型）提取所有合法的目标键路径集合（含嵌套 struct、嵌入 `squash` 字段与 tag 名）；
     - `env` 回调构建路径后，若未设置 `WithEnvPrefix`，**仅接收命中 `target` 已知字段路径（或 `koanf` 已有键前缀）的环境变量**；若设置了 `WithEnvPrefix("APP")`，则只接收 `APP_` 开头的变量（拼错的 `APP_TYPO` 在 `WithStrictKeys()` 下仍能精确报错！）。
     - 同时把匹配到的环境变量路径规范化为目标结构体/已有配置树中对应 key 的真实大小写，确保精准覆盖而不是生成大小写不同的重复兄弟键。
2. **双下划线模式（`WithEnvDelimiter("__")`）**：
   - `APP__DATABASE__MAX_IDLE_CONNS=20` → `database.max_idle_conns = 20`。
   - 允许 YAML 键自由使用 `snake_case`，与团队 JSON/Protobuf 命名彻底统一。

#### 边界 3：零值覆盖（`0` / `false` / `""`）
- 默认层为 `maxbytesmb: 20480`、`enabled: true`、`host: "0.0.0.0"` 时：
  - 覆盖文件或环境变量显式设置 `maxbytesmb: 0`、`enabled: false`、`host: ""`，在 `koanf` 的 `map[string]any` 中该键明确存在，经 `mapstructure/v2` 解码会精确覆盖为 `0` / `false` / `""`（不会因为目标字段已有默认值或非零初始化而回退）。
  - **实现注意**：`LoadContext` 开始前若 `target` 已有脏值，结合 `ZeroFields: false` 还是要求干净结构体？推荐 `koanf` 加载完所有默认层（含 `WithDefaultYAML` / `Defaultable`）后直接解码到 `target`，并且针对 `env` 的空字符串 `FOO=""`（需区分“未设置”和“显式设为空字符串”，`os.LookupEnv` / `env/v2` 原生可区分！）确保显式空值能覆盖默认非空值。

#### 边界 4：`map` 深合并 vs `slice` 整表替换
- `koanf/v2` 合并语义清晰且确定：
  - **`map` 递归深合并**：父层 `{a: 1, b: 2}` + 子层 `{b: 20, c: 3}` → `{a: 1, b: 20, c: 3}`。规范约束：基准默认层不得给动态业务 `map`（如私钥表、路由表）放示例假键。
  - **`slice` 整表替换**：子层重定义列表键时整表覆盖父层列表。规范约束：列表元素内嵌密钥推荐走 `ref+kms://`（在基准或 Nacos 列表里写引用，无需在 `.local.yaml` 重复抄写整张表）。

#### 边界 5：`ref+<scheme>://` 解析规则、去重缓存与安全红线

1. **标准 URI 语法**（对齐 `helmfile/vals`）：
   - 仅当字符串值**以 `ref+` 开头且包含 `://`** 时触发解析（不会误伤 `http://`、`nats://`、`mysql://` 等普通业务 URL）。
   - 格式：`ref+<scheme>://<target>`
   - 支持**整值引用**（如 `dsn: "ref+kms://prod/app#dsn"`），**刻意不支持字符串内嵌模板拼接**（如 `"user:${ref+...}@host"`），保持协议极简、零歧义、低攻击面。
2. **内置零依赖 Resolver（核心包自带）**：
   - `ref+file:///run/secrets/privkey.pem`（默认去除首尾空白/换行；加 `?raw=true` 保留原始字节），原生兼容 K8s Secrets Store CSI Driver 与 Docker Secrets。
   - `ref+env://MOCK_STARROCKS_DSN`（读取指定环境变量，未设置时直接返回 `ErrResolveFailed` Fail-Fast；用于特殊场景给 slice 元素注值）。
3. **单次加载去重缓存与防环**：
   - 同一 `LoadContext` 周期内，创建局部 `resolveCache`（key 为 `scheme + "://" + target`，并在 `alikms` 内部按 `secretName` 做二级缓存），重复引用直接命中内存缓存。
   - 若解析出的值仍以 `ref+` 开头，允许二次展开（例如 `ref+env://SECRET_REF` → `ref+kms://prod/app#token`），但硬限最大深度 `maxResolveDepth = 5`，超限返回 `ErrResolveCycle`。
   - 未注册的 `scheme` 或解析失败，**一律 Fail-Fast 返回 `ErrResolverNotFound` / `ErrResolveFailed`**，严禁静默留空。
4. **日志与错误脱敏红线**：
   - 错误信息只允许包含配置键路径（如 `sink.providers[0].options.dsn`）、`scheme` 和脱敏后的引用标识，**严禁打印任何解析后的明文值**。
   - Debug 日志（若通过 `slog.DebugContext` 记录）仅输出 `key_path`、`scheme`、`duration_ms`。

---

## 5. 独立插件子模块详细设计

### 5.1 统一引导环境变量契约（`WithEnvBootstrap()`）

业务代码保持零远端硬编码；当不设置 `CONFIG_SOURCE`（或设为 `file`）时完全离线运行：

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `CONFIG_SOURCE` | `file` | 逗号分隔的覆盖源链，如 `file`、`nacos`、`nacos,file`（后者优先级高于前者） |
| `CONFIG_TIMEOUT` | `10s` | 远端拉取与 KMS 解析总超时（`time.ParseDuration`） |
| `CONFIG_NACOS_ADDR` | 空 | Nacos 地址列表（逗号分隔 `host:port`） |
| `CONFIG_NACOS_NAMESPACE` | 空 | Nacos Namespace ID（环境隔离） |
| `CONFIG_NACOS_GROUP` | `DEFAULT_GROUP` | Nacos Group |
| `CONFIG_NACOS_DATAID` | 空 | Nacos DataID（如 `wecom-msgaudit.yaml`） |
| `CONFIG_NACOS_FORMAT` | `yaml` | `yaml` / `json` |
| `CONFIG_NACOS_AUTH_MODE` | `auto` | `auto`（优先 RAM/STS）/ `basic` / `none` |
| `CONFIG_NACOS_USERNAME` / `CONFIG_NACOS_PASSWORD` | 空 | 仅 `basic` 模式使用 |
| `CONFIG_KMS_PROVIDER` | `alicloud` | KMS 驱动名 |
| `CONFIG_KMS_REGION` | 空 | 阿里云区域（如 `cn-hangzhou`） |
| `CONFIG_KMS_ENDPOINT` | 空 | 专属 KMS VPC Endpoint（可选） |

> **显式注入 vs 引导注册表**：
> - 每个子模块（`config/source/nacos`、`config/resolver/alikms`）**同时提供**：
>   1. 显式构造器 `nacos.NewSource(cfg)` / `alikms.NewResolver(cfg)`（推荐用于单元测试和显式依赖注入，零全局状态）；
>   2. `init()` 向 `config.RegisterSourceFactory` / `config.RegisterResolverFactory` 注册环境变量工厂（仅供 `WithEnvBootstrap()` 和跨语言 `cfgctl` 匿名导入使用）。

### 5.2 `config/source/nacos` 工程细节

- **Distroless 只读根文件系统兼容**：初始化 `nacos-sdk-go/v2` 时默认设置：
  - `CacheDir: filepath.Join(os.TempDir(), "gox-nacos-cache")`
  - `LogDir: filepath.Join(os.TempDir(), "gox-nacos-log")`
  - `NotLoadCacheAtStart: true`（禁止启动期静默读过期本地快照）
  - `LogLevel: "warn"`，避免 Nacos SDK 在 stdout 刷屏污染业务 JSON 日志。
- **超时与连接生命周期**：每次 `Load(ctx)` 遵守 `ctx` 截止时间（将剩余时间映射为 `TimeoutMs`），拉取完成后及时关闭临时 Nacos client，避免在纯启动拉取场景下泄漏后台长连接与心跳 goroutine！

### 5.3 `config/resolver/alikms` 工程细节

- **双 Scheme 支持**：
  1. `ref+kms://<secret-name>[#<json-key>][?version=<stage>]`：调用阿里云 KMS Secrets Manager `GetSecretValue`；带 `#json-key` 时解析 JSON 对象取指定字段，不带时返回整段明文。
  2. `ref+kms-cipher://<base64-ciphertext>`：调用 KMS `Decrypt` 接口解密密文（适用于把密文直接存入 Nacos/Git、降低凭据实例成本的场景）。
- **零静态 AK 身份链**：直接复用阿里云官方 `credentials-go` 默认凭据链，自动覆盖：
  1. ACK **RRSA**（OIDC Token 换 STS 临时凭据）；
  2. ECS **实例 RAM Role**（Metadata 换临时凭据）；
  3. 专属 KMS **mTLS ClientKey**（私有化/IDC）；
  4. 本地联调 `~/.aliyun` / 临时环境变量。
- **单次启动 Secret 批量去重缓存**：
  - 一个服务常有 5~15 个字段指向同一个 Secret（如 `prod/wecom#corpsecret`、`prod/wecom#oss_ak`、`prod/wecom#oss_sk`、`prod/wecom#starrocks_dsn`）。
  - `alikms.Resolver` 在单次解析上下文中按 `(secretName, versionStage)` 加锁/去重缓存整个 Secret JSON，将 N 次 KMS RPC 压缩为 **1 次**。

---

## 6. 业务落地范式与跨语言协同

### 6.1 场景 A：容器化微服务（默认推荐）

```go
loader := config.NewLoader(
	config.WithStrictKeys(),
	config.WithEnvBootstrap(), // 未配 CONFIG_SOURCE 时默认纯本地 config.yaml + config.local.yaml + Env
)

var cfg AppConfig
if err := loader.LoadContext(ctx, configPath, &cfg); err != nil {
	return nil, err
}
```

- **本地开发**：读 `config/config.yaml` + `config/config.local.yaml`（gitignored）。
- **K8s 原生挂盘（ESO / ACK Secret Manager / CSI）**：保持默认 `CONFIG_SOURCE=file`，把 Secret 挂到 `/app/config/config.local.yaml` 或配合 `ref+file:///run/secrets/...`，应用零云 SDK 依赖。
- **ECS / 虚拟机 / K8s 直连 Nacos + KMS**：业务只需匿名引入两个子模块并注入 `CONFIG_SOURCE=nacos` 等环境变量，业务代码一行不改：
  ```go
  import (
      "github.com/chinayin/gox/config"
      _ "github.com/chinayin/gox/config/source/nacos"
      _ "github.com/chinayin/gox/config/resolver/alikms"
  )
  ```

### 6.2 场景 B：单二进制零文件启动 CLI

```go
//go:embed defaults.yaml
var defaultYAML []byte

loader := config.NewLoader(
	config.WithDefaultYAML(defaultYAML),
	config.WithOptionalFile(),
	config.WithStrictKeys(),
)

var cfg CLIConfig
if err := loader.LoadContext(ctx, configPath, &cfg); err != nil {
	return nil, err
}
```

### 6.3 跨语言工具 `cfgctl`（独立仓库）

`cfgctl` 作为独立仓库依赖 `github.com/chinayin/gox/config` + `config/source/nacos` + `config/resolver/alikms`，只需约 150 行 CLI 入口调用 `loader.Render(ctx, basePath)` 即可产出合并并解密后的 YAML / JSON / `.env`（原子写 `0600` 至内存盘 `/dev/shm` 或 K8s `emptyDir: { medium: Memory }`），为 Node.js / Python 服务提供完全同源的配置与密钥分发能力。

---

## 7. 从旧版 `gox/config`（`v1.0.0` / Viper）迁移对照表

| 旧版 `v1.0.0` 用法 | `v1.x` 新版用法（`koanf/v2`） | 说明 |
|---|---|---|
| `loader.GetViper().UnmarshalExact(&cfg)` | `config.NewLoader(config.WithStrictKeys())` | 严格键校验内置为一等公民，彻底移除 `GetViper()` |
| 结构体写 `default:"8080"` tag | 基准 `config/config.yaml` 或 `WithDefaultYAML(defaultYAML)` | 消除多信源漂移，彻底移除 `creasty/defaults` |
| `loader.Load(path, &cfg)` | 保留 `loader.Load(path, &cfg)`，推荐 `loader.LoadContext(ctx, path, &cfg)` | 支持远端拉取超时与取消 |
| `loader.LoadDirectory(dir, &Cfg{})` 返回 `[]any` | `config.LoadDirectory[Cfg](ctx, loader, dir)` 返回 `[]*Cfg` | Go 1.26 泛型，消除类型断言 |
| `loader.GetString("a.b")` | 统一通过反序列化后的强类型 `cfg.A.B`（动态渲染用 `loader.Render`） | `Loader` 彻底无状态、并发安全 |
| YAML 禁止下划线键名 | 默认 `_` 兼容旧部署；新项目可选 `WithEnvDelimiter("__")` 放开 `snake_case` | 渐进式支持，不强制改现有 K8s env |
| YAML 里留空键 `corpid: ""` 防 env 失效 | 可直接省略，env 覆盖原生生效 | 彻底解决 `viper#761` |

---

## 8. 测试矩阵、Benchmark 与分阶段施工计划

### 8.1 必须覆盖的单元测试矩阵

1. **分层优先级**：`DefaultYAML < Defaultable < BaseFile < Source1 < Source2 < LocalFile < Env`。
2. **零值覆盖**：`0` / `false` / `""` 覆盖非零默认值（文件覆盖与 Env 覆盖均验证）。
3. **动态 map 大小写保真**：含大写字符的 map key（如 `X-Api-Key`、`V1`）合并与解析后保持原样。
4. **`map` 深合并 vs `slice` 整表替换**：嵌套 map 保留未覆盖兄弟键；slice 完整替换。
5. **环境变量全场景**：未在 YAML 声明的字段被 Env 覆盖；无前缀模式不把 `PATH`/`HOME` 误判为未知键；`WithEnvPrefix` 拼错键在 `WithStrictKeys()` 下精确报错；`WithEnvDelimiter("__")` 正确映射 `snake_case` 键。
6. **严格键校验（`WithStrictKeys`）**：顶层拼错键、嵌套 struct 拼错键、切片元素内 struct 拼错键均返回 `ErrUnmarshalFailed`；`map[string]any` 自由字段不误报。
7. **无状态与并发安全**：单个 `Loader` 并发多 goroutine 加载不同文件（`-race` 零竞态、互不串数据）。
8. **`WithOptionalFile`**：`path == ""` 或文件不存在时配合 `WithDefaultYAML` / `Source` 正常启动；未开选项时返回 `ErrReadFailed`。
9. **`ref+` 解析管道**：标量 / 动态 map / slice 嵌套展开；Env 注入的 `ref+` 同样展开；重复引用命中去重缓存（断言底层 `Resolver.Resolve` 仅调用 1 次）；循环引用返回 `ErrResolveCycle`；未知 scheme 返回 `ErrResolverNotFound`；失败错误信息不包含已解密明文。
10. **错误边界**：`LoadDirectory[T]` 遇到 `Validate()` 失败时**只**命中 `ErrValidationFailed`，不误命中 `ErrReadFailed`；`target == nil` 或非指针返回 `ErrInvalidTarget`。
11. **超时与取消**：慢速 mock `Source`/`Resolver` 在 `WithTimeout(50ms)` 下及时返回超时错误且不泄漏 goroutine。
12. **性能 Benchmark**：对比旧 `viper` 与新 `koanf/v2` 的 `Load` 耗时（ns/op）、内存分配（B/op、allocs/op）及编译产物体积。

### 8.2 分批施工 PR 拆分（全部合入 `v1.x`）

为保证每个 PR 体积可控、易于逐行 Review，拆分为 3 个独立 PR 依次推进：

| 批次 | 分支 / PR 目标 | 交付内容 |
|---|---|---|
| **PR-A** | `feat/v1-config-koanf-core` → `v1.x` | 彻底移除 `viper` 与 `creasty/defaults`；落地 `koanf/v2` 核心 `Loader`、`WithDefaultYAML` / `WithOptionalFile` / `WithStrictKeys` / `WithEnvDelimiter` / 泛型 `LoadDirectory[T]` / `Render`、全量单测与 Benchmark；同步 `config/README*.md` 并删除旧草稿 `docs/CONFIG_DEFAULTS_DESIGN.md`。 |
| **PR-B** | `feat/v1-config-resolver-pipeline` → `v1.x` | 落地 `Source` / `Resolver` 接口、`WithSource` / `WithResolver` / `WithEnvBootstrap` / `WithTimeout`、全树 `ref+` 递归解析与去重缓存、内置 `file` & `env` Resolver 及完整单测。 |
| **PR-C** | `feat/v1-config-drivers` → `v1.x` | 落地独立子模块 `config/source/nacos` 与 `config/resolver/alikms`（各自独立 `go.mod`、distroless 适配、RRSA/ECS 身份链、单次 Secret 去重缓存、CI 矩阵验证）。 |

---

## 9. 评审确认项（拍板后即可启动 PR-A）

1. **`Loader.Get*` 与 `GetViper()` 彻底移除**：确认 `v1.x` 直接移除（业务统一走强类型 struct + `Render()`），无需在 `v1.x` 保留兼容桩？
2. **默认环境变量分隔符**：确认默认保持 `"_"` 兼容现有部署，新服务通过 `WithEnvDelimiter("__")` 开启 `snake_case` 支持？（还是直接在 `v1.x` 把默认改为 `"__"`？）
3. **`Defaultable` 接口去留**：是否保留轻量 `Defaultable`（`SetDefaults(func(key string, value any))`）作为代码默认层，还是彻底收口为“要么 `config.yaml`、要么 `WithDefaultYAML`”？
4. **KMS 驱动优先级**：PR-C 阶段 `config/resolver/alikms` 是否同时实现 `ref+kms://`（凭据管家）与 `ref+kms-cipher://`（对称解密）两种 scheme？
