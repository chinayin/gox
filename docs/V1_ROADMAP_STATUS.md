# gox v1.x 全面排查记录与演进路线

> **文档类型：中间态追踪文档**（各阶段落地完成并同步 README 后按 `docs/ARCHITECTURE.md` 规范删除）。
> **范围**：整合全仓代码审计（5 个子包、测试、CI、工程卫生）以及 `LOG_CALLER_TRIM_DESIGN.md`、`CONFIG_DEFAULTS_DESIGN.md`、`wecom-msgaudit-sdk/docs/CONFIG_AND_SECRET_DISTRIBUTION_DESIGN.md` 三份设计方案的综合落地规划。

## 1. 概述

仓库已发布 `v1.0.0`，当前 `go test -race ./...` 与 `go vet ./...` 全部通过。但在向团队更多微服务推广以及规划远端配置与密钥分发前，全仓排查暴露出若干 P0/P1 缺陷，同时三份跨仓库设计文档在 `gox/config` 与 `gox/log` 上存在方案交叉。

本文档记录全部问题、对三份设计方案的 Review 修正结论，以及保持 `v1` 完全向后兼容的三阶段修复与演进路线（P0 → P1 → P2）。

---

## 2. 现有代码问题清单（按优先级）

### P0 — 功能缺陷、资源泄漏或异常死锁

1. **`idgen`：`SetDefault(nil)` 导致全局生成器永久卡死**（`idgen/generator.go:17-22`）
   - `CompareAndSwap(nil, &g)` 会写入指向 `nil` 接口的非空指针，此后 `Default()` 返回 `nil`、`MustDefault()` panic，而重新 `SetDefault(real)` 又返回 `ErrAlreadyInitialized`。
2. **`idgen/snowflake`：时钟回拨静默重置与负数越界 panic**（`idgen/snowflake/snowflake.go`）
   - `Generate()` 在 `now < n.time` 时直接重置 `step = 0`，存在时钟回拨重复 ID 风险。
   - `Base32()` / `Base58()` 对负数 ID 直接下标越界 panic。
3. **`log/zap`：文件输出模式下句柄泄漏且无法 `Sync()`**（`log/zap/adapter.go:49-65`）
   - `NewHandler` / `New` 丢弃了 `zapLogger` 引用，只返回 `slog.Handler` / `*slog.Logger`，进程退出时无法刷盘也无法关闭文件句柄。
4. **`config`：仅配 `default` tag 的字段无法被环境变量覆盖**（`config/loader.go:51-71`、`config/defaults.go:13-27`）
   - `creasty/defaults` 直接写入 Go struct，未进入 Viper 已知键空间，触发 `spf13/viper#761` 导致环境变量静默失效；且缺少环境变量覆盖单测。

### P1 — 边界 Bug、序列化与易用性坑

5. **`idgen`：`idgen.ID` 无法序列化**（`idgen/id.go:6-51`）
   - 全部字段私有且未实现 `MarshalJSON`/`UnmarshalJSON`/`MarshalText`/`UnmarshalText`/`sql.Scanner`/`driver.Valuer`，放入 DTO 会序列化为 `{}`。
6. **`log`：级别/格式解析大小写敏感 & `Close()` 吞错且非幂等**（`log/logger.go:22-27, 106-119`）
   - `LOG_LEVEL=DEBUG`、`LOG_FORMAT=JSON` 会静默退回 `info`/`console`；`f.Close()` 错误被丢弃且重复调用 `Close()` 无保护。
7. **`config`：`Loader` 复用串数据 & `LoadDirectory` 缺陷**（`config/loader.go:51-120, 199-210`）
   - 同一 `Loader` 连续调用 `Load()` 会残留上次 `SetDefault` 与 `.local.yaml` 状态。
   - `LoadDirectory` 对 `loader.Load` 返回的错误重复用 `ErrReadFailed` 包装，导致校验错误同时命中 `ErrReadFailed` 与 `ErrValidationFailed`。
   - `createInstance(nil)` 直接 panic；`isLocalConfig` 区分大小写与 `isConfigFile` 不一致。
8. **`cli`：输出抖动、颜色残留、脱敏漏网与 Cobra 适配回退缺失**
   - `cli/banner.go:87-96`：`AutoAddFlags` 遍历 map 导致输出顺序随机抖动。
   - `cli/banner.go:58-61`：`WithWriter` 重定向到文件/buffer 后未重判 `useColor`，会写入 ANSI 转义码。
   - `cli/banner.go:267-270`：`maskSensitiveArgs` 遇 `-` 开头的密码值会跳过遮蔽导致泄露。
   - `cli/cobra/adapter.go:21-26`：`GetName()` 未在 `cmd.Short` 为空时回退到 `cmd.Name()`/`cmd.Use`。
9. **`validator`：缺 `Unwrap()`、不支持 `json` tag 报错字段名、`snowflake_id` 过宽**
   - `validator/validator.go:157-184`：`TranslatedError` 未实现 `Unwrap() error`，无法被 `errors.As(err, &validator.ValidationErrors)` 识别。
   - 未提供 `WithTagName("json")` 与 `ValidateVar`/`ValidateCtx`。
   - `validator/builtin/snowflake.go:11-29`：`uint64 > math.MaxInt64` 也会通过校验。

### 工程卫生与文档偏差

- `version.go` 仍为 `"0.1.0"`（最新 tag 已为 `v1.0.0`）。
- `go.mod` 为 `go 1.26`（按团队规范统一写 `go 1.26.0`）。
- `doc.go` 列出大量不存在的包，遗漏实际存在的 `cli`、`config`、`idgen`。
- `README.md` 仍写 Go 1.25+；`log/README*.md` 返回值签名仍写旧版 `*slog.Logger`，遗漏 `*Logger`、`Close()`、`NewNop()`、`AddCaller`。
- 本机 `./bin/golangci-lint` 执行被 SIGKILL（exit 137），需重新安装校验。

---

## 3. 三份设计方案的架构级 Review 结论

### 3.1 `docs/LOG_CALLER_TRIM_DESIGN.md`（落地前必改 3 点）

1. **移除 `"/<repoName>/"` 字符串切片兜底**：遇到 `v2` 模块路径或通用仓库名（如 `api`/`sdk`/`gox`）会误裁第三方库路径；改为初始化期从 `cwd` 向上查找最近 `go.mod` 所在目录作为项目根目录前缀。
2. **明确 `Options.AddCaller` 零值语义**：修正注释，避免调用方误以为零值 `Options{}` 会默认开启 `AddCaller`。
3. **对齐 `log/zap` 并修复泄漏**：为 `log/zap` 补齐可关闭/`Sync()` 的入口，并将 `CallerFull`/`CallerShort`/`CallerRelative` 统一映射到 `zapcore.CallerEncoder`。
4. **顺手预留 `ContextAttrs func(context.Context) []slog.Attr`**：零外部依赖满足团队规范“每条日志自动附加 `request_id` 与 `trace_id`”的需求。

### 3.2 `docs/CONFIG_DEFAULTS_DESIGN.md`（与 `Loader` 无状态改造合并）

- 方向完全正确：收敛默认值单一信源（容器服务走 `config.yaml` + `.local.yaml` + Env；单二进制 CLI 走 `WithDefaultYAML` + `WithOptionalFile` + `WithStrictKeys`）。
- 与 `Loader` 无状态重构、环境变量绑定修复、泛型 `LoadDirectory[T any]` 合并在 P1 一次落地。

### 3.3 `wecom-msgaudit-sdk/docs/CONFIG_AND_SECRET_DISTRIBUTION_DESIGN.md`（落地前必改 4 点）

1. **合并与 `ref+` 解析顺序修正**：必须先完成全层级合并（defaults < base < overlay sources < local < env），再统一递归解析 `ref+`，最后 `Unmarshal` + `Validate()`，确保通过 Env 注入的 `ref+` 也能展开。
2. **规避 Viper `AllSettings()` 全键小写化陷阱**：`ref+` 树解析不得破坏动态 map 中区分大小写的 key。
3. **支持显式注入 Option**：除 `init()` 注册表供环境变量自动装配外，核心 API 必须提供 `WithSource(...)` / `WithResolver(...)` 显式注入，满足团队“无包级可变全局状态”与单测隔离规范。
4. **`cfgctl` 独立建仓 & 暂不做热更新**：`cfgctl` 不进入 `gox` 仓；P2 先落 `LoadContext` + 10s 超时 + KMS 单次加载去重缓存 + Fail-Fast，暂不引入 `WatchableSource` 与 `cfgctl serve`。

---

## 4. 分阶段落地路线

### 阶段 P0（目标 `v1.0.1`）— 止血、稳定性与工程卫生

- [x] `idgen`：`SetDefault(nil)` 防护；`snowflake` 时钟回拨保护与负数 `Base32`/`Base58` 防越界；`idgen.ID` 实现 JSON/Text/SQL 序列化；新增 `NewNodeWithConfig`。
- [x] `log` & `log/zap`：`log` 大小写不敏感解析、`Close()` 幂等与错误返回；`log/zap` 新增可关闭/`Sync()` 构造并修复资源泄漏。
- [x] `cli` & `cli/cobra`：`AutoAddFlags` 排序、`WithWriter` 重算颜色、`maskSensitiveArgs` 修复 `-` 开头密码值、`GetName()` 回退 `cmd.Name()`/`cmd.Use`。
- [x] `validator`：`TranslatedError.Unwrap()`、`WithTagName("json")`、`ValidateVar`/`ValidateCtx`、`ValidateSnowflakeID` 收紧 `uint64` 上界。
- [x] 工程卫生：`go.mod`（`go 1.26.0`）、`version.go`、`doc.go`、README 同步、修复本机 `golangci-lint`。

### 阶段 P1（`v1.x` 分支）— `log` 路径裁剪与 `config` 基于 `koanf` 独立重构

- [x] `gox/log`：遵循 Go `log/slog` 官方标准落地 caller 裁剪（含 `log/zap` 对齐、`ContextAttrs` 扩展点与 `Benchmark` 门禁）；已同步 README 并删除中间态 `docs/LOG_CALLER_TRIM_DESIGN.md`。
- [x] `gox/config`（阶段 A + 阶段 B）：已彻底移除 `viper`、`creasty/defaults`、`GetViper()` 与 `Defaultable`；基于 `koanf/v2` 落地无状态 `Loader`、`WithDefaultYAML` / `WithOptionalFile` / `WithOverlayFiles` / `WithStrictKeys` / `WithEnvDelimiter`、泛型 `LoadDirectory[T]`、`Render` / `RenderRedacted`、`${<scheme>:<target>}` 单次非递归展开与 `taintedPaths` 报错脱敏、内置 `secretfile`(`os.Root`) & `env` Resolver；已删除 `docs/CONFIG_DEFAULTS_DESIGN.md`。

### 阶段 P2（`v1.x` 分支 + 独立子模块）— 阶段 C 独立远端驱动

- [x] 独立子模块 `config/provider/nacos`（薄封装官方 `nacos-sdk-go/v2`，支持自建开源 + 阿里云 MSE，强制 Fail-Fast）与 `config/resolver/alikms`（薄封装阿里云最新官方 `alibabacloud-secretsmanager-client-go-v2`，支持 AAP `ClientKey`、相对/绝对 `Prefix`、`ScopedResolver` + `singleflight` 去重缓存）及多模块 CI 矩阵。

---

## 5. 待拍板决策记录

| 编号 | 决策项 | 当前状态 |
|---|---|---|
| D1 | `gox/config` 底层引擎 | **已拍板**：`v1.x` 基于 `knadh/koanf/v2` 彻底重构，不背 Viper 历史债务，升级后完全移除 `viper` |
| D2 | `gox/log` JSON 格式 `source` 字段形态 | **已拍板**：遵循 Go `log/slog` 官方标准（保留 `*slog.Source` 对象结构，通过 `ReplaceAttr` 裁剪 `File`） |
| D3 | 中间态设计文档生命周期 | **已拍板**：功能上线同步 README 后删除，仓内常驻保留 `docs/ARCHITECTURE.md` |
| D4 | P0 改动与 `v1.x` 分支策略 | **已拍板**：建立 `v1.x` 集成分支，P0 通过独立 PR 合入 `v1.x`，后续阶段全部合入 `v1.x` 后统一合并 `main` |
