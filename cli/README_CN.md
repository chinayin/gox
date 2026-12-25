# CLI

[English](README.md)

为 Go 应用提供专业的命令行输出格式化。

## 特性

- 面向交互式终端的启动横幅（`Print`）
- 面向容器 / K8s 的单行 `log/slog` 结构化启动日志（`Log`、`LogWith`、`Attrs`）
- 自动颜色检测（遵循 NO_COLOR 环境变量）
- 命令适配器支持自动提取并脱敏参数
- 流式 API，易于配置
- 可自定义输出流，便于测试

## 快速开始

```go
import "github.com/chinayin/gox/cli"

func main() {
    cli.NewStartup("MyApp", "v1.0.0").
        AddSection(
            cli.NewSection("配置").
                Add("端口", 8080).
                Add("工作线程", 4),
        ).
        AddEndpoint("健康检查", "http://localhost:8080/health").
        Print()
}
```

输出：

```
MyApp v1.0.0
--------------------------------------------------------------------------------

配置
  端口:                8080
  工作线程:            4

服务端点
  健康检查:            http://localhost:8080/health

--------------------------------------------------------------------------------
✓ 服务启动成功
  按 Ctrl+C 优雅关闭
```

## Cobra 适配器

自动提取应用信息和参数：

```go
import (
    "github.com/chinayin/gox/cli"
    clicobra "github.com/chinayin/gox/cli/cobra"
    "github.com/spf13/cobra"
)

var rootCmd = &cobra.Command{
    Use:     "myapp",
    Version: "1.0.0",
    RunE:    run,
}

func run(cmd *cobra.Command, args []string) error {
    adapter := clicobra.NewAdapter(cmd)
    
    // 自动提取名称、版本和已修改的参数
    cli.NewStartupWithAdapter(adapter).
        AutoAddFlags("help", "version").
        AddSection(
            cli.NewSection("配置").
                Add("端口", port).
                Add("调试模式", debug),
        ).
        Print()
    
    return nil
}
```

## 结构化日志输出（K8s / 容器环境）

在 K8s 或容器环境中通过 stdout 采集 JSON 日志时，请先初始化 `gox/log` 并调用 `slog.SetDefault`，然后使用 `Log()`（或 `LogWith(logger)`）替代 `Print()`：

```go
// 先完成 gox/log 初始化并 slog.SetDefault
startup := cli.NewStartupWithAdapter(clicobra.NewAdapter(cmd)).
    AutoAddFlags("help", "version").
    AddSection(
        cli.NewSection("Configuration").
            Add("Config", configPath).
            Add("Auth Mode", cfg.AuthMode),
    ).
    AddEndpoint("HTTP", cfg.HTTPAddr)

// 以单条 INFO 结构化日志输出（自动跟随 slog 的 JSON/Text 格式与输出目标）
startup.Log()
```

分组标题、配置项键名与端点名称会自动规整为 `snake_case`（如 `"Auth Mode"` → `"auth_mode"`、`"HTTP"` → `"http"`）；Cobra 适配器实现了 `AppNamer`，日志中的 `app` 字段使用程序名（根命令的 `Name()`），而 `Print()` 使用根命令的 `Short`。在 `serve` 等子命令里直接传当前 `cmd` 即可：名称与版本仍取自根命令，参数取自 `cmd`。需要显示其他名称时，使用 `cli.NewStartup(name, version).WithAdapter(adapter)`。

## API 参考

### Startup

```go
func NewStartup(name, version string) *Startup
func NewStartupWithAdapter(adapter CommandAdapter) *Startup
func (s *Startup) WithWriter(w io.Writer) *Startup
func (s *Startup) WithAdapter(adapter CommandAdapter) *Startup
func (s *Startup) AutoAddFlags(excludeNames ...string) *Startup
func (s *Startup) AddSection(section *Section) *Startup
func (s *Startup) AddEndpoint(name, url string) *Startup
func (s *Startup) Print()
func (s *Startup) Log()
func (s *Startup) LogWith(logger *slog.Logger)
func (s *Startup) Attrs() []slog.Attr
```

### Section

```go
func NewSection(title string) *Section
func (s *Section) Add(key string, value any) *Section
```

### CommandAdapter & AppNamer

```go
type CommandAdapter interface {
    GetName() string
    GetVersion() string
    GetFlags() map[string]FlagInfo
}

// 可选扩展接口：为结构化日志提供简短应用名（如 cobra 根命令的 Name()）
type AppNamer interface {
    GetAppName() string
}
```

## 文档

完整文档和高级用法请查看 [doc.go](./doc.go) 或 [pkg.go.dev](https://pkg.go.dev/github.com/chinayin/gox/cli)

## 相关包

- [cli/cobra](./cobra) - Cobra 框架适配器
