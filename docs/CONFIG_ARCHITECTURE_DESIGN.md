# `gox/config` v1.x 独立配置架构设计方案（基于 `koanf/v2`）

> **状态**：设计定稿中（随 `gox/config` 实现完成后一并合入 `v1.x`）
> **目标模块**：`github.com/chinayin/gox/config` 及独立扩展子模块 `config/provider/*`、`config/resolver/*`
> **适用范围**：聚焦 Go 生态，一套代码无缝运行于 **本机 `go run` / Docker Compose / ECS / Kubernetes**（零外部 Agent、零 InitContainer 强绑定）。
> **前置架构约束**：遵循 [docs/ARCHITECTURE.md](./ARCHITECTURE.md) 的四条架构边界（薄层封装、根模块零云 SDK 依赖、重驱动独立 `go.mod`、冷路径确定性与 Fail-Fast）。

---

## 1. 概述与重构目标

### 1.1 为什么在 `v1.x` 彻底重构

旧版 `gox/config`（`v1.0.0`）基于 `spf13/viper` + `creasty/defaults`，在生产使用与远端配置/密钥治理中暴露出四类根因级障碍：

1. **环境变量盲区（`viper#761`）**：`AutomaticEnv()` 仅对已知键生效，迫使业务在 `config.yaml` 保留大量“禁止删除”的空占位键。
2. **强制全键小写（`viper#373`）**：`AllSettings()` 将所有 map key 强制转小写，破坏动态 map（HTTP Headers、路由表、带大小写业务键）。
3. **单体状态污染与下划线冲突**：`Loader` 复用同一 `*viper.Viper` 易串数据；`SetEnvKeyReplacer(".", "_")` 迫使 YAML 键禁止 `snake_case`，与仓库 `.golangci.yaml` 强制的 `tagliatelle`（`json`/`yaml`/`mapstructure` 统一 `snake_case`）冲突；传递依赖重、CVE 面大。
4. **默认值多信源漂移**：`creasty/defaults` 的 struct `default` tag、`Defaultable` 与仓库 `config.yaml` 并存且不互通，极易漂移。

**`v1.x` 定位**：不背历史技术债务，**完全移除 `spf13/viper`、`creasty/defaults`、`Defaultable` 与逃生舱 `GetViper()`**，基于 **`knadh/koanf/v2`** 构建极薄、独立、生产级的 Go 配置内核。

### 1.2 融合的社区成熟设计范式

| 参考项目 | 吸收的核心思想 | 在 `gox/config` 中的落点 |
|---|---|---|
| **`knadh/koanf/v2`** | Provider / Parser 正交解耦、保留动态 map 大小写、轻量模块化、原生 `mapstructure/v2` | 底层配置树合并、YAML/Env/File/RawBytes 加载与严格反序列化 |
| **`opentelemetry-collector/confmap`** | `Provider` 抽象、确定性分层合并、**`${<scheme>:<target>}`** 内嵌引用与 `$$` 转义 | 统一占位符展开（支持整值与 DSN 拼接）、单次非递归防注入 |
| **`go-kratos/kratos/v2/config`** | 极简配置源解耦、Functional Options 显式注入 | 显式 `WithProvider(...)` / `WithResolver(...)` 无全局可变状态装配 |

### 1.3 四个核心设计目标

1. **极薄无泄漏**：对外只暴露 `gox/config` 自身契约，不泄漏 `*koanf.Koanf` 或任何第三方库类型。
2. **严格单一信源**：业务只二选一——常规服务走“基准 `config/server.yaml` + 可选覆盖 + `.local.yaml` + Env”；单二进制 CLI 走“`//go:embed defaults.yaml` + `WithOptionalFile()`”。
3. **一套 Go 代码通吃 4 种环境**：本机离线开发、Docker Compose、ECS 虚拟机、Kubernetes 共享同一套加载逻辑，不强依赖 K8s InitContainer 或外部守护进程；运行期对 Nacos / KMS 零长连接强依赖。
4. **纵深安全与确定性**：无状态并发安全、严格键校验（`ErrorUnused: true` + `ZeroFields: true` + `WeaklyTypedInput: false`）、单次非递归占位符解析防注入、`os.Root` 沙箱防越权读文件、`taintedPaths` 防解码/校验报错回显明文密钥。

---

## 2. 模块拓扑、命名与多 `go.mod` 依赖治理

### 2.1 统一命名规范（`provider` + `resolver`）

放弃 `source`（避免与源码概念及 `gox/log` 的 `slog.Source` 冲突），统一 **目录名 = 接口名 = Option 名**：
- **配置提供者**：`config/provider/<name>`、`config.Provider`、`WithProvider(...)`、`ErrProviderNotFound`
- **引用解析器**：`config/resolver/<name>`、`config.Resolver` / `config.ScopedResolver`、`WithResolver(...)`、`ErrResolverNotFound`

### 2.2 目录与子模块划分

```text
github.com/chinayin/gox/
├── go.mod                          # 根模块：仅引 koanf/v2 轻量核心，彻底移除 viper 与 creasty/defaults
├── config/                         # 核心包（零云 SDK、零 Nacos SDK 依赖）
│   ├── doc.go                      # 包文档与使用范式
│   ├── errors.go                   # 哨兵错误（统一 "gox/config: ..." 前缀，禁止双包）
│   ├── interfaces.go               # Provider / Resolver / ScopedResolver / Validatable
│   ├── options.go                  # 全部 Functional Options
│   ├── loader.go                   # 无状态 Loader、Load / LoadContext / Render / RenderRedacted / 泛型 LoadDirectory[T]
│   ├── parser.go                   # YAML 解析器 + 内置标准库 JSON(UseNumber) 解析器
│   ├── env.go                      # 环境变量映射、CONFIG_* 引导变量过滤与单/双下划线策略
│   ├── resolve.go                  # 全树 ${<scheme>:<target>} 单次扫描解析、$$ 转义、taintedPaths 脱敏
│   ├── resolver_builtin.go         # 内置零依赖 Resolver：secretfile(基于 os.Root 白名单) / env
│   ├── registry.go                 # 可选环境变量引导装配胶水（仅感知 CONFIG_PROVIDERS / CONFIG_TIMEOUT）
│   └── *_test.go                   # 完整单测矩阵 + Benchmark
│
├── config/provider/nacos/          # [独立子模块] 独立 go.mod，tag: config/provider/nacos/v0.1.0
│   ├── go.mod                      # 基于标准库 net/http 对接 Nacos OpenAPI（零磁盘 I/O、零 SDK 泄漏）
│   ├── nacos.go
│   └── nacos_test.go
│
└── config/resolver/alikms/         # [独立子模块] 独立 go.mod，tag: config/resolver/alikms/v0.1.0
    ├── go.mod                      # require github.com/chinayin/gox + 阿里云 KMS/credentials SDK
    ├── alikms.go                   # 共享 KMS(kms-20160105) 与专属 KMS 3.0(AAP ClientKey) + ScopedResolver 去重缓存
    └── alikms_test.go
```

> **关于多云 KMS 协议现状**：云凭据管家（Secrets Manager）业界没有类似 OSS/S3 的统一线协议（KMIP 仅覆盖底层密码机密钥，不覆盖应用凭据与 RDS 轮转）。因此 `gox/config` 采用**薄抽象 + 独立子模块**：当前只按需落地团队在用的 `config/resolver/alikms`，业务代码与 YAML 均只面向 `${kms:...}` 契约，未来若接入其他云或 Vault，业务代码与 YAML 零修改、仅按需新增独立子模块即可。

### 2.3 根 `go.mod` 依赖变化（净瘦身）

- **移除**：`github.com/spf13/viper`（及间接依赖 `afero`/`fsnotify`/`locafero`/`cast`/`gotenv`/`go-toml/v2`）、`github.com/creasty/defaults`。
- **新增**：`github.com/knadh/koanf/v2`、`parsers/yaml`（基于 `gopkg.in/yaml.v3`）、`providers/file`、`providers/rawbytes`、`providers/env/v2`、`providers/confmap`。
- **内置 JSON 解析器**：核心包直接用标准库 `encoding/json` + `dec.UseNumber()` 实现 ~15 行解析器，避免大整数变 `float64`。

---

## 3. 公共 API 契约设计（编码级蓝图）

### 3.1 核心正交接口（`config/interfaces.go`）

遵循 YAGNI：不保留 `Defaultable`，不预埋未实现的 `Watch` 接口。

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
	Name() string
	Format() Format
	Load(ctx context.Context) ([]byte, error)
}

// Resolver 定义可插拔的占位符引用解析器，对应语法 ${<scheme>:<target>}。
type Resolver interface {
	// Scheme 返回协议名（小写字母/数字/连字符），如 "kms"、"kms-cipher"、"secretfile"、"env"。
	Scheme() string
	// Resolve 根据原始 target 解析真实值；严禁在 error 中回显已解密的明文密钥。
	Resolve(ctx context.Context, target string) (string, error)
}

// ScopedResolver 为可选扩展接口：适用于持有长生命周期客户端（如 KMS Client / STS 凭据），
// 但需要将结果缓存严格限定在“单次 LoadContext / Render 生命周期内”的解析器。
// 每次加载调用 NewScope() 创建临时作用域（内部用 singleflight 去重），加载结束即随作用域 GC 回收。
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

统一使用 `"gox/config: ..."` 前缀，每个阶段只包对应一层哨兵错误：

```go
package config

import "errors"

var (
	ErrNotFound         = errors.New("gox/config: not found")
	ErrReadFailed       = errors.New("gox/config: read failed")
	ErrMergeFailed      = errors.New("gox/config: merge failed")
	ErrResolveFailed    = errors.New("gox/config: resolve reference failed")
	ErrUnmarshalFailed  = errors.New("gox/config: unmarshal failed")
	ErrValidationFailed = errors.New("gox/config: validation failed")
	ErrInvalidTarget    = errors.New("gox/config: target must be a non-nil pointer to struct")
	ErrProviderNotFound = errors.New("gox/config: provider not registered")
	ErrResolverNotFound = errors.New("gox/config: resolver not registered")
)
```

### 3.3 `Loader` 与全部 `Option`（`config/options.go` & `config/loader.go`）

`Loader` 实例完全无状态、不可变、天然并发安全；引导装配的 `Provider`/`Resolver` 在 `NewLoader`（或内部 `sync.Once`）中实例化以复用连接与 STS 凭据。

```go
// --- 默认层与多文件覆盖 ---
func WithDefaultYAML(data []byte) Option         // 配合 //go:embed defaults.yaml 单二进制零文件启动
func WithOptionalFile() Option                   // 主配置文件为空或不存在时跳过
func WithOverlayFiles(paths ...string) Option    // 位于主文件之后、远端 Provider/.local.yaml 之前的多环境覆盖文件
func WithoutLocalFile() Option                   // 禁用自动合并 <name>.local.yaml

// --- 环境变量控制 ---
func WithoutEnv() Option
func WithEnvPrefix(prefix string) Option         // 推荐显式设置，如 "APP"
func WithEnvDelimiter(sep string) Option         // 默认 "_" 兼容旧部署；推荐 "__" 完美支持 snake_case

// --- 解码与严格性 ---
func WithStrictKeys() Option                     // mapstructure ErrorUnused: true，拼错键/废弃键 Fail-Fast
func WithTagName(tag string) Option              // 默认 "mapstructure"

// --- 插件化远端源与占位符解析 ---
func WithProvider(providers ...Provider) Option
func WithResolver(resolvers ...Resolver) Option
func WithFileResolverRoots(dirs ...string) Option // 内置 secretfile 根目录白名单（基于 Go 1.26 os.Root，默认 ["/run/secrets", "/etc/secrets"]）
func WithAllowEnvRef(allow bool) Option           // 默认 false：环境变量值不触发 ${...} 展开，防恶意注入
func WithEnvBootstrap() Option                    // 按 CONFIG_PROVIDERS / CONFIG_TIMEOUT 自动装配已注册驱动
func WithTimeout(d time.Duration) Option          // 默认 10s
```

`Loader` 核心方法：

```go
func NewLoader(opts ...Option) *Loader
func (l *Loader) Load(path string, target any) error
func (l *Loader) LoadContext(ctx context.Context, path string, target any) error
func (l *Loader) Render(ctx context.Context, path string) (map[string]any, error)
func (l *Loader) RenderRedacted(ctx context.Context, path string) (map[string]any, error)
func LoadDirectory[T any](ctx context.Context, l *Loader, dir string) ([]*T, error)
```

---

## 4. 统一占位符语法 `${<scheme>:<target>}` 与防注入设计

### 4.1 语法设计与典型用法

借鉴 OpenTelemetry Collector (`confmap`)，全仓统一使用 **`${<scheme>:<target>}`**，同时支持**整值替换**与**字符串内嵌拼接**（特别适合拼装数据库 DSN 与 URL）：

```yaml
database:
  # 内嵌拼接：RDS 双账号轮转时 AccountName 与 AccountPassword 同时交替，单次加载自动去重为 1 次 KMS RPC
  dsn: "mysql://${kms:db/core/order_rw#AccountName}:${kms:db/core/order_rw#AccountPassword}@rm-bp1.mysql.rds.aliyuncs.com:3306/order_db?parseTime=true"

wecom:
  # 整值引用
  corpsecret: "${kms:wecom/msgaudit#corpsecret}"
  # 保留字面量示例：无冒号的 ${VAR} 原样不动；如需字面输出 ${kms:...} 使用 $$ 转义
  webhook_template: "alert for ${service_name} (literal: $${kms:example})"
```

支持的内置与扩展 Scheme：

| Scheme | 语法示例 | 来源 | 说明 |
|---|---|---|---|
| `${kms:...}` | `${kms:db/core/order_rw?version=ACSCurrent#AccountPassword}` | `config/resolver/alikms` | 阿里云 KMS 凭据管家；**`?version` 必须在 `#json-key` 之前**（符合 RFC 3986）；JSON 解析强制 `UseNumber()` |
| `${kms-cipher:...}` | `${kms-cipher:<base64-ciphertext>}` | `config/resolver/alikms` | KMS 对称解密；直接透传原始 Base64，不经 URL 转义 |
| `${secretfile:...}` | `${secretfile:/run/secrets/privkey.pem}` | 核心内置 | 基于 Go 1.26 `os.Root` 白名单 + 常规文件校验 + 1 MiB 上限 + 默认 `TrimRight("\r\n")` |
| `${env:...}` | `${env:MOCK_STARROCKS_DSN}` | 核心内置 | 读取指定环境变量（禁止读 `CONFIG_*` 引导变量），缺失 Fail-Fast |

### 4.2 四条防误伤与防注入安全铁律

针对 `${...}` 语法最关键的两个顾虑——“会不会误伤配置里原本的 `${...}`”以及“会不会被注入攻击”——解析器执行四条硬约束：

1. **绝不误伤普通 `${VAR}`**：
   - 无冒号的占位符（如 `${PORT}`、`${host}`、Nginx/PromQL/告警模板）**100% 原样保留不处理**。
   - 带冒号的 `${scheme:target}`：
     - 仅当 `scheme` 符合合法标识（`^[a-z][a-z0-9-]*$`）：若已注册对应 `Resolver` 则展开；若未注册：
       - 对保留内置/已知前缀（如 `kms`、`kms-cipher`、`secretfile`、`env`）未注册时直接 Fail-Fast 返回 `ErrResolverNotFound`（防止忘记匿名导入 `alikms` 导致把 `${kms:...}` 原样当密码连库！）；
       - 如需在业务文本里保留字面 `${kms:...}`，使用 **`$$` 转义**（`$${kms:...}` → `${kms:...}`）。
2. **严格单次扫描，禁止二次递归展开（彻底防注入与防环）**：
   - 解析器从左到右单次扫描原字符串中的所有 `${scheme:target}` 并替换为结果；
   - **被替换进来的密钥明文绝不再做二次扫描！** 即使某个密钥/环境变量的值里碰巧包含 `${secretfile:...}` 或 `${kms:...}`，也会被当作普通纯文本直接保留，彻底消灭链式注入攻击与死循环。
3. **环境变量默认不触发 `${...}` 解析（`WithAllowEnvRef(false)`）**：
   - 只有配置文件 / Nacos 里的 `${...}` 会被展开；环境变量默认作为纯字面量覆写，阻断恶意 Env 注入。
4. **`taintedPaths` 全路径报错脱敏**：
   - 只要一个字符串值触发过任意 `${...}` 展开（无论整值还是 DSN 内嵌片段），该配置键路径即记入 `taintedPaths`。
   - Step 8（`mapstructure` 解码，实测 `v2.5.0` 报错会回显原始值）或 Step 9（`Validate()` 校验）出错时，统一经 `sanitizeError` 脱敏，仅保留字段路径与错误类型，绝不泄露明文。`RenderRedacted` 同步遮蔽全部 `taintedPaths` 与敏感关键字字段。

---

## 5. 核心加载管线与精确合并边界

### 5.1 七步无状态执行管线（优先级从低到高）

```mermaid
flowchart TD
    S0["单次 LoadContext / Render\n应用默认 10s 超时 + 局部 koanf 实例 + 校验 target"] --> S1
    S1["1. 内嵌默认基底\nWithDefaultYAML -> rawbytes + yaml"] --> S2
    S2["2. 主配置文件\npath -> file (不存在且开启 WithOptionalFile 则跳过)"] --> S3
    S3["3. 多环境覆盖文件 (可选)\nWithOverlayFiles -> file"] --> S4
    S4["4. 远端 Provider 覆盖层 (按序)\nWithProvider / CONFIG_PROVIDERS -> rawbytes"] --> S5
    S5["5. 本地局部覆盖\n<name>.local.yaml (存在即合并; WithoutLocalFile 可关)"] --> S6
    S6["6. 配置层 ${scheme:target} 单次展开\n(ScopedResolver.NewScope 单次去重缓存 + taintedPaths 记录)"] --> S7
    S7["7. 环境变量覆写\n(剔除 CONFIG_*; 无前缀仅覆写配置树已有叶子键; WithAllowEnvRef 默认 false)"] --> S8
    S8["8. 强类型反序列化\nZeroFields:true, WeaklyTypedInput:false, ErrorUnused:strictKeys\n报错按 taintedPaths 脱敏"] --> S9
    S9["9. 业务强校验\nValidatable.Validate() (多错汇总 + taintedPaths 脱敏)"]
```

### 5.2 关键实现细节（均经 `mapstructure/v2` 与 `koanf/v2` 核查）

1. **`CONFIG_*` 引导变量隔离与无前缀 Env 护栏**：
   - 所有 Env 读取一律跳过 `CONFIG_*` 引导变量，避免撞车业务 `config.timeout`。
   - 推荐 `WithEnvPrefix("APP")` + `WithEnvDelimiter("__")`（全面对齐 `.golangci.yaml` `snake_case` 规范）。
   - 未设 `WithEnvPrefix` 时，**仅允许 Env 覆盖基础配置层中已存在的叶子路径**（忽略大小写匹配并还原原大小写），保证 `LoadContext` 与 `Render` 行为一致且不把 `PATH`/`HOME` 灌入配置树。
2. **`mapstructure/v2` 严格配置**：
   - `ZeroFields: true`（杜绝复用非零结构体时切片/字段残留脏数据）；
   - `WeaklyTypedInput: false`（杜绝 `-1` 溢出为 `MaxUint64`、`{}` 静默转空切片、`bool` 转 `"1"/"0"`、`""` 静默转 `0`）；
   - 显式组合 `DecodeHook`：`StringToTimeDurationHookFunc` + `StringToSliceHookFunc(",")` + `TextUnmarshallerHookFunc` + 受控的 `stringToBasicScalarHookFunc`（严格转换 Env 传入的合法字符串标量，拒绝非法空串或负数转无符号）。
3. **YAML `null` / 空块防护与大小写保真**：
   - 过滤覆写 map 节点的 `nil` 空块，防止 `server:`（空块）意外抹平默认层整棵 `server` 子树；
   - `koanf/v2` 原生保留动态 `map` 的所有 key 原始大小写。

---

## 6. 独立插件子模块：Nacos 与 阿里云 KMS 最佳实践

### 6.1 统一引导环境变量（`WithEnvBootstrap()`）

核心 `config` 包仅感知 `CONFIG_PROVIDERS` 与 `CONFIG_TIMEOUT`，各子模块参数完全自闭在子模块内：

| 所属模块 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `config` 核心 | `CONFIG_PROVIDERS` | `file` | 逗号分隔的覆盖源，如 `file`、`nacos`、`nacos,file` |
| `config` 核心 | `CONFIG_TIMEOUT` | `10s` | 远端拉取与 KMS 解析总超时 |
| `config/provider/nacos` | `CONFIG_NACOS_ADDR` | 空 | Nacos HTTP 地址列表（逗号分隔） |
| `config/provider/nacos` | `CONFIG_NACOS_NAMESPACE` | 空 | Nacos Namespace ID（环境隔离） |
| `config/provider/nacos` | `CONFIG_NACOS_GROUP` | `DEFAULT_GROUP` | Nacos Group |
| `config/provider/nacos` | `CONFIG_NACOS_DATAID` | 空 | Nacos DataID |
| `config/provider/nacos` | `CONFIG_NACOS_FORMAT` | `yaml` | `yaml` / `json` |
| `config/provider/nacos` | `CONFIG_NACOS_AUTH_MODE` | `auto` | `auto`（优先 RAM/STS）/ `basic` / `none` |
| `config/provider/nacos` | `CONFIG_NACOS_USERNAME` / `PASSWORD` | 空 | 仅 `basic` 模式 |
| `config/resolver/alikms` | `CONFIG_KMS_AUTH_MODE` | `client_key` | `client_key`（默认，KMS 3.0 AAP ClientKey，适用面最广）/ `oidc`（ACK RRSA/OIDC）/ `ram`（ECS RAM Role/默认凭据链） |
| `config/resolver/alikms` | `CONFIG_KMS_PREFIX` | 空 | 可选凭据名前缀（如 `dev`/`uat`/`prod`/`aws-us-dev`/`aws-sg-prod`）；留空原样查找，`/` 开头绝对路径跳过前缀 |
| `config/resolver/alikms` | `CONFIG_KMS_REGION` | 空 | 阿里云区域（如 `cn-hangzhou`） |
| `config/resolver/alikms` | `CONFIG_KMS_ENDPOINT` | 空 | KMS VPC 内网 Endpoint |
| `config/resolver/alikms` | `CONFIG_KMS_CLIENT_KEY_FILE` / `PASSWORD` / `CA_FILE` | 空 | `client_key` 模式凭证（同时支持在 Go 结构体/本地配置中显式传入 `alikms.Config`） |

### 6.2 `config/provider/nacos`：标准库 `net/http` 直连 OpenAPI

- 不引入重型 `nacos-sdk-go/v2`（避免 `CloseClient()` 失败路径阻塞 `#912`、只读容器无 `/tmp` 崩溃、本地脏快照回退及十余 MB 体积膨胀）。
- 直接使用标准库 `net/http`（~150 行）对接 Nacos OpenAPI：
  - 原生绑定 `ctx` 超时与取消，支持多节点故障转移与指数退避重试；
  - **零磁盘 I/O**（免疫只读根文件系统）、**零常驻后台 goroutine**，启动拉完即断开；
  - 支持 `none`、`basic`（`/nacos/v1/auth/login`）与阿里云 MSE RAM/STS 签名鉴权。

### 6.3 `config/resolver/alikms`：阿里云 KMS 3.0 隔离、鉴权与去重最佳实践

1. **多环境隔离与相对/绝对路径规则（支持配置结构体与环境变量双通道）**：
   - 支持在 Go 代码/本地配置中通过 `alikms.Config` 显式配置（`Endpoint`、`ClientKeyFile`、`ClientKeyPassword`、`CAFile`、`Prefix` 等），或通过 `CONFIG_KMS_*` 环境变量自动装配。
   - **相对路径 vs 绝对路径**：`Prefix` 支持任意环境/地域标识（如 `dev`、`uat`、`prod`、`aws-us-dev`、`aws-sg-prod`），留空则原样查找；非空时自动规范尾斜杠，对相对路径（`${kms:db/core/order_rw#AccountPassword}`）拼接前缀，对 `/` 开头绝对路径（`${kms:/shared/ai/ocr#api_key}`）跳过前缀；禁止相对路径包含 `..`。
   - **安全底线在云端而非环境变量**：通过阿里云 RAM Policy / KMS 3.0 AAP 策略硬性限定各环境仅可访问对应前缀，错配直接 `403 AccessDenied`（Fail-Fast）。
2. **多环境鉴权策略（默认 `client_key`，支持 ACK OIDC）**：
   - **`client_key`（默认，适用面最广）**：KMS 3.0 AAP（应用接入点）生成的 `ClientKey` 私钥文件 + 密码 + CA 证书，统一覆盖 ECS / Docker / 私有化 / K8s；
   - **`oidc`（ACK 集群增强）**：开启 ACK RRSA / OIDC，通过 ServiceAccount 自动换 STS 临时凭据，零静态密钥文件；
   - **`ram`（共享 KMS / ECS Role）**：走 `credentials-go` 默认凭据链。
3. **实现 `ScopedResolver`（防 STS 限流 + 批量去重）**：
   - `alikms.Resolver` 实例长期复用单一 KMS Client 与凭据链；
   - 每次 `LoadContext` / `Render` 调用 `NewScope()` 创建临时作用域，内部用 `singleflight.Group` 按 `(secretName, versionStage)` 去重（如同一条 DSN 引用 `#AccountName` 和 `#AccountPassword` 只触发 **1 次** KMS RPC），加载完成即 GC 回收；
   - 从 `ctx.Deadline()` 映射剩余超时到 Tea `RuntimeOptions`，对 `Throttling`/5xx 做带 `ctx` 的指数退避重试，捕获 `*tea.SDKError` 时只输出 `Code` 与 `RequestId`。
4. **轮转策略（前期极简）**：
   - 阿里云 KMS 无长连接推送，前期统一走 **启动期拉一次 + RDS 双账号轮转 + Pod 滚动重启**，Go 应用零运行期 KMS 依赖与额外复杂度。

---

## 7. 四种运行环境的统一 Go 落地方式

同一份 Go 代码，无需修改，靠环境变量平滑切换：

```go
loader := config.NewLoader(
	config.WithEnvPrefix("APP"),
	config.WithEnvDelimiter("__"),
	config.WithStrictKeys(),
	config.WithEnvBootstrap(), // 未设 CONFIG_PROVIDERS 时完全离线本地运行
)

var cfg AppConfig
if err := loader.LoadContext(ctx, configPath, &cfg); err != nil {
	return nil, err
}
```

| 运行环境 | 配置加载方式 | 外部依赖 |
|---|---|---|
| **本机 `go run`** | `config/server.yaml` + `config/server.local.yaml` | 零云依赖，断网可跑 |
| **Docker Compose** | 挂载 `config/server.local.yaml` 或传环境变量 | 零云依赖 |
| **ECS / 虚拟机** | `config/server.yaml` + `CONFIG_PROVIDERS=nacos` + ECS RAM Role / AAP ClientKey | 进程内短连接启动拉取 |
| **Kubernetes** | 挂载 Secret `.local.yaml`，或设 `CONFIG_PROVIDERS=nacos` + ACK RRSA 进程内直连 | 无需 InitContainer |

---

## 8. 旧版 `v1.0.0`（Viper）迁移对照表

| 旧版 `v1.0.0` | `v1.x` 新版（`koanf/v2`） | 说明 |
|---|---|---|
| `loader.GetViper().UnmarshalExact(&cfg)` | `config.NewLoader(config.WithStrictKeys())` | 严格键校验内置，彻底移除 `GetViper()` |
| struct `default:"..."` / `Defaultable` | `config/server.yaml` 或 `WithDefaultYAML(defaultYAML)` | 严格单一信源，消除漂移 |
| `loader.Load(path, &cfg)` | 保留 `Load`，推荐 `LoadContext(ctx, path, &cfg)` | 支持远端拉取超时与取消 |
| `loader.LoadDirectory(dir, &Cfg{})` (`[]any`) | `config.LoadDirectory[Cfg](ctx, loader, dir)` (`[]*Cfg`) | Go 1.26 泛型，消除断言与错误双包 |
| `loader.GetString("a.b")` | 强类型 `cfg.A.B`（脱敏诊断用 `RenderRedacted`） | `Loader` 彻底无状态、并发安全 |
| 仅 `_`、禁止 YAML 下划线键 | 默认 `_` 兼容旧部署；推荐 `WithEnvPrefix` + `WithEnvDelimiter("__")` | 对齐 `.golangci.yaml` `snake_case` 规范 |

---

## 9. 测试矩阵与分批实施计划

### 9.1 必须覆盖的核心单测与 Benchmark

1. **分层优先级**：`DefaultYAML < BaseFile < OverlayFiles < Provider1 < Provider2 < LocalFile < Env`。
2. **零值与 `null` 边界**：`0`/`false`/`""` 覆盖非零默认值；YAML 空块不误抹父层 map；`ZeroFields: true` 不残留脏字段。
3. **严格类型安全**：`WeaklyTypedInput: false` 拒绝 `-1` 转 `uint`、`{}` 转切片、`""` 静默转 `int`/`time.Duration`；`time.Duration`/`netip.Addr`/`idgen.ID` 正常解码。
4. **动态 map 大小写保真**：含大写 key（`X-Api-Key`、`V1`）原样保留。
5. **环境变量与隔离**：`CONFIG_*` 永不污染业务配置；无前缀模式不泄露 `PATH`/`HOME`；`WithEnvPrefix` + `WithEnvDelimiter("__")` 正确映射 `snake_case` 且拼错键报 `ErrUnmarshalFailed`。
6. **严格键校验**：顶层、嵌套 struct、切片内 struct 拼错键均报错；自由 `map[string]any` 不误报。
7. **并发无状态**：单 `Loader` 多 goroutine 并发 `LoadContext` 不同文件（`-race` 零竞态）。
8. **占位符 `${scheme:target}` 安全与灵活度**：
   - 整值替换与 DSN 多段内嵌拼接（`${kms:a#AccountName}:${kms:a#AccountPassword}@host`）；
   - 无冒号 `${VAR}` 原样保留；`$${kms:foo}` 转义为字面 `${kms:foo}`；
   - **单次非递归防注入**：mock Resolver 返回值为 `${secretfile:/etc/passwd}` 时绝不二次展开；
   - `os.Root` 拦截 `../` 与软链逃逸；拒绝目录/超 1 MiB 文件；默认 `WithAllowEnvRef(false)` 阻断 Env 注入；
   - `?version=ACSCurrent#AccountPassword` RFC 3986 顺序与 `kms-cipher` Base64 `+`/`/`/`=` 完整保留。
9. **报错脱敏与 `RenderRedacted`**：明文密钥落入 `int` 字段触发 `mapstructure` 报错时，断言 `err.Error()` **不含明文**；`RenderRedacted` 遮蔽全部 `taintedPaths` 与敏感键。
10. **`ScopedResolver` 去重与 `CONFIG_KMS_PREFIX`**：同条 DSN 引用同一 Secret 的 2 个字段仅触发 1 次 mock RPC；不同 `LoadContext` 之间不复用陈旧缓存；前缀拼接正确。
11. **超时与错误链**：慢速 mock Provider/Resolver 超时退出无 goroutine 泄漏；`LoadDirectory[T]` 校验失败仅命中 `ErrValidationFailed`。
12. **Benchmark 对比**：对比新 `koanf/v2` 与旧 `viper` 的加载耗时、内存分配与二进制体积。

### 9.2 分批开发步骤（与本设计文档一并在 `v1.x` 验收合入）

| 批次 | 内容 |
|---|---|
| **阶段 A（核心重构）** | 移除 `viper` / `creasty/defaults` / `Defaultable` / `GetViper()`；落地 `koanf/v2` 无状态 `Loader`、`WithDefaultYAML`/`WithOptionalFile`/`WithOverlayFiles`/`WithStrictKeys`/`WithEnvDelimiter`、内置 JSON(`UseNumber`) 解析器、泛型 `LoadDirectory[T]`、`Render`/`RenderRedacted`、全量单测与 Benchmark；清理旧草稿 `docs/CONFIG_DEFAULTS_DESIGN.md`。 |
| **阶段 B（`${...}` 解析管线）** | 落地 `Provider` / `Resolver` / `ScopedResolver`、`WithProvider`/`WithResolver`/`WithFileResolverRoots`/`WithAllowEnvRef`/`WithEnvBootstrap`/`WithTimeout`、单次非递归 `${scheme:target}` 展开（含 DSN 拼接与 `$$` 转义）、`taintedPaths` 报错脱敏、内置 `secretfile`(`os.Root`) & `env` Resolver 及完整安全单测。 |
| **阶段 C（独立驱动子模块）** | 落地独立子模块 `config/provider/nacos`（标准库 `net/http` OpenAPI）与 `config/resolver/alikms`（共享/专属 KMS 3.0 双模式、`CONFIG_KMS_PREFIX`、`ScopedResolver` + `singleflight` 去重）及多模块 CI 矩阵。 |
