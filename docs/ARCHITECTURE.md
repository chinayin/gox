# gox 技术架构文档

> 本文档为 `github.com/chinayin/gox` 的常驻技术架构文档，定义基础库定位、模块边界、第三方依赖治理、性能与稳定性红线，以及 `docs/` 文档生命周期规则。

## 1. 概述

`gox` 是团队内部的 Go 基础库，面向业务微服务、基础设施组件与 CLI 工具提供统一、可复用的底层能力（日志、配置、参数校验、ID 生成、CLI 启动展示等）。

**核心定位**：**薄层封装 + 优先成熟第三方库 + 稳定性和性能优先**。

- 不重复造成熟轮子（如日志编码、结构校验、配置文件解码、CLI 解析均基于标准库或社区成熟库做薄封装）。
- 不直接把第三方库的缺陷与破坏性变更透传为团队公共 API 契约。
- 严格控制根模块依赖体积，避免业务仓为引入一个小包而被迫拉入云厂商 SDK 或重型中间件依赖。

---

## 2. 四条架构硬边界

### 2.1 根模块保持“轻核薄封装”

根 `go.mod`（`github.com/chinayin/gox`）只允许承载高频、通用、无云厂商绑定的轻量核心包：

| 子包 | 角色定位 | 底层依赖策略 |
|---|---|---|
| `log` | `log/slog` 薄封装，负责入口初始化、文件句柄管理与 `source` 路径裁剪 | Go 标准库（零第三方依赖） |
| `log/zap` | 高吞吐日志适配层（`zap` → `slog.Handler`） | `go.uber.org/zap`（存量保留在根模块） |
| `config` | 统一配置加载管道（默认层 + 文件/远端覆盖源 + 环境变量 + `${<scheme>:<target>}` 密钥解析 + 校验） | 基于 `knadh/koanf/v2` 薄封装（v1.x 彻底移除 Viper 历史债务），核心层零云 SDK 依赖 |
| `validator` | 结构体校验与中英文翻译封装 | `go-playground/validator/v10` |
| `idgen` | 统一 ID 生成抽象与 Snowflake 实现 | 零第三方依赖 |
| `cli` / `cli/cobra` | 统一启动信息收集、脱敏与双形态输出（Banner / `log/slog`） | `golang.org/x/term`、`spf13/cobra`（存量保留） |

**硬红线**：严禁向根 `go.mod` 引入任何云厂商 SDK（阿里云/AWS/GCP）、配置/注册中心 SDK（Nacos/Apollo/Consul）、OTel 导出器、数据库或 MQ 驱动。

### 2.2 重驱动与云适配一律独立子 Module

凡依赖云厂商 SDK 或重型外部协议栈的扩展包，必须以**独立子 `go.mod` + 独立 SemVer Tag**（如 `config/provider/nacos/v0.1.0`）按需引入：

```text
github.com/chinayin/gox/
├── go.mod                      # 根模块：轻量基础核心，零云 SDK 依赖
├── log/                        # 标准库 slog 薄封装
├── log/zap/                    # zap 适配层（存量）
├── config/                     # 配置内核：Provider / Resolver 接口、boot.yaml 引导与本地加载管线
├── config/provider/nacos/      # 独立 go.mod：开源 Nacos & 阿里云 MSE 配置提供者
├── config/resolver/alikms/     # 独立 go.mod：阿里云 KMS 3.0 密钥解析驱动
├── validator/                  # validator/v10 薄封装
├── idgen/                      # ID 生成抽象与 Snowflake
└── cli/                        # CLI 启动输出与 Cobra 适配
```

### 2.3 `gox` 保持纯库定位，独立工具单独建仓

面向多语言（Node.js / Python / Docker / K8s InitContainer）的配置分发工具（如 `cfgctl`）拥有独立的二进制发布、容器镜像、全量云 SDK 依赖与 Helm 生命周期，**不放入 `gox` 仓库**，而是作为独立仓库消费 `gox/config` 及各驱动子模块。

### 2.4 不对外暴露底层第三方配置引擎类型

- `v1.x` 重构 `gox/config` 后**彻底移除 `viper` 及其逃生舱 `GetViper()`**，所有配置能力（默认层、严格键检查、`Provider`/`Resolver`、环境变量映射）全部在 `gox/config` 自身抽象层闭合，不将 `koanf` 或任何底层库类型泄漏到公共 API 契约中。
- 不新增包级可变全局状态；所有新组件和插件优先支持通过构造器 / Functional Options 显式注入，全局注册表仅作为 `boot.yaml` 引导装配的薄胶水。

### 2.5 多模块发版与 Tag 规范

Go 多模块仓库中，子模块的 Git Tag 必须带相对目录前缀，且发版前**严禁在已打 Tag 的子模块 `go.mod` 中保留本地 `replace`**（Go 工具链拉取外部依赖时会忽略子模块内的 `replace`）：

- **根模块 Tag**：`vX.Y.Z`（如 `v1.1.0`）
- **子模块 Tag**：`config/provider/nacos/vX.Y.Z`、`config/resolver/alikms/vX.Y.Z`
- **版本策略**：
  - 子模块处于早期演进期可独立从 `v0.1.0` 起步（如 `koanf` / `kratos/contrib` / `aws-sdk-go-v2` 模式），仅在自身变更时升级；
  - 也可在接口稳定后与主模块保持锁步同版本号（如全套 `v1.1.0`，降低团队内部版本对齐心智）。
- **两阶段发版顺序**：
  1. 先将改动合入 `main`，更新 `version.go` 并打根模块 Tag（如 `v1.1.0`）；
  2. 将各子模块 `go.mod` 中的 `github.com/chinayin/gox` 升至该根 Tag、删除 `replace github.com/chinayin/gox => ../../..` 并 `go mod tidy`，提交后再打对应子模块 Tag。

---

## 3. 冷热路径性能与稳定性原则

```mermaid
flowchart LR
    subgraph HotPath["热路径（高频运行期）"]
        Log["gox/log\n每条日志输出"]
        Idgen["gox/idgen\n高频 ID 生成"]
        Val["gox/validator\n每次请求校验"]
    end

    subgraph ColdPath["冷路径（进程启动期）"]
        Cfg["gox/config\n启动加载与密钥解析"]
        Cli["gox/cli\n启动 Banner 与参数展示"]
    end

    HotPath -->|"红线：初始化预计算 / 零多余反射与正则 / 零 panic / Benchmark 门禁"| Perf["高性能与稳定运行"]
    ColdPath -->|"红线：无状态隔离 / 严格键检查 / Fail-Fast 超时 / 零明文密钥泄露"| Safe["确定性与安全启动"]
```

- **热路径要求**：
  - `log`：路径裁剪前缀在 `New()` 初始化期一次性推导，运行期 `ReplaceAttr` 仅做简单字符串前缀裁剪，禁止二次查栈、禁止正则、禁止磁盘 I/O。
  - `idgen`：`Generate()` 严禁出现静默重复 ID 或负数编码越界 panic；时钟回拨必须受控处理。
  - `validator`：翻译器与规则在 `New()` 一次性注册完成，请求期只读无写入锁争用。
- **冷路径要求**：
  - `config`：`Loader` 本身无状态污染（单次加载隔离）；支持严格键检查防拼写静默失效；基础设施引导收敛到可选 `boot.yaml`（`WithBootFile`）；远端拉取必须带 `context.Context` 超时（默认 `10s`），Nacos 默认 Fail-Fast 且开放 `AllowSnapshotFallback` 选项；同一 KMS Secret 单次启动通过 `ScopedResolver` + `singleflight` 去重缓存；解码/校验错误与 `RenderRedacted` 自动脱敏，严禁输出明文密钥。
  - `cli`：输出顺序确定性（排序后输出）；非 TTY writer 自动关闭 ANSI 颜色；敏感参数严格脱敏。

---

## 4. `docs/` 文档生命周期规范

遵循团队 `scaffold` 规范，仓库 `docs/` 下所有文档均使用 `UPPER_SNAKE_CASE.md` 命名，并按生命周期分为两类：

1. **常驻技术架构文档（长期保留并随演进同步更新）**：
   - `docs/ARCHITECTURE.md`：本文件，记录整体架构边界、模块拓扑与工程原则。
   - 后续如引入稳定不变的跨包协议（如 `${<scheme>:<target>}` 占位符规范），可沉淀为独立常驻参考文档。
2. **中间态功能设计 / 整改追踪文档（功能上线后删除）**：
   - 面向单个特性的设计草案（如 `LOG_CALLER_TRIM_DESIGN.md`、`CONFIG_DEFAULTS_DESIGN.md`）或阶段性整改计划（如 `V1_ROADMAP_STATUS.md`）。
   - **清理规则**：对应功能或阶段全部实现、测试通过、并同步更新至包内 `README.md` / `README_CN.md` 后，**在收尾提交中删除该中间态文档**，避免过时设计文档留在仓内误导后续开发者。
