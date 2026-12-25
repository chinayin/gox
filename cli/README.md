# CLI

[中文文档](README_CN.md)

Professional command-line output formatting for Go applications.

## Features

- Clean, professional startup banners for interactive terminals (`Print`)
- Single-line structured `log/slog` startup output for containers / K8s (`Log`, `LogWith`, `Attrs`)
- Automatic color detection (respects NO_COLOR)
- Command adapter support for auto-extracting and masking CLI parameters
- Fluent API for easy configuration
- Customizable output writer for testing

## Quick Start

```go
import "github.com/chinayin/gox/cli"

func main() {
    cli.NewStartup("MyApp", "v1.0.0").
        AddSection(
            cli.NewSection("Configuration").
                Add("Port", 8080).
                Add("Workers", 4),
        ).
        AddEndpoint("Health", "http://localhost:8080/health").
        Print()
}
```

Output:

```
MyApp v1.0.0
--------------------------------------------------------------------------------

Configuration
  Port:                8080
  Workers:             4

Server Endpoints
  Health:              http://localhost:8080/health

--------------------------------------------------------------------------------
✓ Server started successfully
  Press Ctrl+C to shutdown gracefully
```

## Cobra Adapter

Automatically extract application info and parameters:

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
    
    // Automatically extracts name, version, and changed flags
    cli.NewStartupWithAdapter(adapter).
        AutoAddFlags("help", "version").
        AddSection(
            cli.NewSection("Configuration").
                Add("Port", port).
                Add("Debug", debug),
        ).
        Print()
    
    return nil
}
```

## Structured Logging (K8s / Containers)

For services running in Kubernetes or containers where stdout is collected as JSON logs, use `Log()` (or `LogWith(logger)`) instead of `Print()` after initializing `gox/log` and calling `slog.SetDefault`:

```go
// Initialize gox/log and slog.SetDefault first
startup := cli.NewStartupWithAdapter(clicobra.NewAdapter(cmd)).
    AutoAddFlags("help", "version").
    AddSection(
        cli.NewSection("Configuration").
            Add("Config", configPath).
            Add("Auth Mode", cfg.AuthMode),
    ).
    AddEndpoint("HTTP", cfg.HTTPAddr)

// Emit a single structured INFO record (follows slog JSON/text handler)
startup.Log()
```

Keys are normalized to `snake_case` (e.g. `"Auth Mode"` -> `"auth_mode"`, `"HTTP"` -> `"http"`), and the Cobra adapter uses the program name (the root command's `Name()`) for the `app` field while keeping the root command's `Short` for `Print()`. Inside a subcommand such as `serve`, pass the current `cmd`: name and version still come from the root command, flags from `cmd`. To report another name, use `cli.NewStartup(name, version).WithAdapter(adapter)`.

## API Reference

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

// Optional interface for providing a short app identifier in structured logs.
type AppNamer interface {
    GetAppName() string
}
```

## Documentation

For complete documentation and advanced usage, see [doc.go](./doc.go) or [pkg.go.dev](https://pkg.go.dev/github.com/chinayin/gox/cli)

中文文档请查看 [README_CN.md](./README_CN.md)

## Related Packages

- [cli/cobra](./cobra) - Cobra framework adapter
