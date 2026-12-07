package log

import (
	"context"
	"log/slog"
)

// Level 日志级别
const (
	LevelDebug = "debug"
	LevelInfo  = "info"
	LevelWarn  = "warn"
	LevelError = "error"
)

// Format 日志格式
const (
	FormatJSON    = "json"
	FormatConsole = "console"
)

// Output 输出目标
const (
	OutputStdout      = "stdout"
	OutputStderr      = "stderr"
	OutputFileDefault = "runtime/log/app.log" // 默认日志文件路径
)

// CallerFormat 调用位置路径展示模式
const (
	CallerRelative = "relative" // 默认：裁剪主模块/项目根目录前缀 -> internal/fetcher/fetcher.go:156
	CallerShort    = "short"    // 极简：仅保留父目录+文件名 -> fetcher/fetcher.go:156
	CallerFull     = "full"     // 原始：保留 Go slog 默认完整路径（零裁剪开销）
)

// Options 日志配置选项
type Options struct {
	Level        string                                // 日志级别: debug, info, warn, error（大小写不敏感）
	Format       string                                // 日志格式: json, console（大小写不敏感）
	Output       string                                // 输出目标: stdout, stderr, /path/to/file
	AddCaller    bool                                  // 是否添加调用位置信息（DefaultOptions 默认 true；零值 struct 为 false）
	CallerFormat string                                // 调用位置路径模式: relative(默认), short, full
	CallerPrefix string                                // 可选：显式指定需裁剪的路径前缀（留空时自动探测主模块路径与项目根目录）
	ContextAttrs func(ctx context.Context) []slog.Attr // 可选：从 context 提取公共日志字段（如 request_id、trace_id）
}

// DefaultOptions 返回默认配置
func DefaultOptions() Options {
	return Options{
		Level:        LevelInfo,
		Format:       FormatConsole,
		Output:       OutputStdout,
		AddCaller:    true,
		CallerFormat: CallerRelative,
	}
}
