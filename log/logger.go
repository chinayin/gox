package log

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Logger 包装 slog.Logger 并管理资源
// 实现 io.Closer 接口
type Logger struct {
	*slog.Logger
	closeOnce sync.Once
	cleanup   func() error
	closeErr  error
}

// 确保 Logger 实现 io.Closer 接口
var _ io.Closer = (*Logger)(nil)

// Close 释放日志资源（如文件句柄），幂等且返回关闭错误
func (l *Logger) Close() error {
	l.closeOnce.Do(func() {
		if l.cleanup != nil {
			l.closeErr = l.cleanup()
		}
	})
	return l.closeErr
}

// New 创建 Logger，使用标准库实现
// 返回的 Logger 需要在应用退出时调用 Close() 释放资源
func New(opts Options) (*Logger, error) {
	// 解析级别
	level := parseLevel(opts.Level)

	// 配置 HandlerOptions
	handlerOpts := &slog.HandlerOptions{
		Level:       level,
		AddSource:   opts.AddCaller,
		ReplaceAttr: buildSourceReplacer(opts),
	}

	// 选择输出
	writer, cleanup, err := getWriter(opts.Output)
	if err != nil {
		return nil, err
	}

	// 选择格式（大小写不敏感）
	var handler slog.Handler
	if strings.EqualFold(strings.TrimSpace(opts.Format), FormatJSON) {
		handler = slog.NewJSONHandler(writer, handlerOpts)
	} else {
		handler = slog.NewTextHandler(writer, handlerOpts)
	}

	handler = WrapContextHandler(handler, opts.ContextAttrs)

	return &Logger{
		Logger:  slog.New(handler),
		cleanup: cleanup,
	}, nil
}

// NewWithHandler 使用自定义 Handler 创建 Logger
// 类似 cli.NewStartupWithAdapter
func NewWithHandler(handler slog.Handler) *slog.Logger {
	return slog.New(handler)
}

// NewWithCloser 使用自定义 Handler 与资源释放函数创建 Logger
func NewWithCloser(handler slog.Handler, closeFn func() error) *Logger {
	return &Logger{
		Logger:  slog.New(handler),
		cleanup: closeFn,
	}
}

// NewNop 返回一个静默的 Logger，所有的日志输出都会被丢弃
// 常用于单元测试或不想输出日志的场景
func NewNop() *Logger {
	return &Logger{
		Logger: slog.New(slog.DiscardHandler),
	}
}

// slogLevelMap 日志级别映射表
var slogLevelMap = map[string]slog.Level{
	LevelDebug: slog.LevelDebug,
	LevelInfo:  slog.LevelInfo,
	LevelWarn:  slog.LevelWarn,
	LevelError: slog.LevelError,
}

// getWriter 根据 Output 获取输出目标
// 返回 writer, cleanup 函数, error
func getWriter(output string) (io.Writer, func() error, error) {
	switch output {
	case OutputStdout, "":
		return os.Stdout, nil, nil
	case OutputStderr:
		return os.Stderr, nil, nil
	default:
		// 确保目录存在
		if err := EnsureOutputDir(output); err != nil {
			return nil, nil, err
		}

		// 打开文件
		// #nosec G304 -- output 来自配置文件，由用户控制
		f, err := os.OpenFile(output, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrOpenFile, err)
		}

		// 返回文件和 cleanup 函数
		return f, f.Close, nil
	}
}

// parseLevel 解析日志级别（大小写不敏感）
func parseLevel(level string) slog.Level {
	if lvl, ok := slogLevelMap[strings.ToLower(strings.TrimSpace(level))]; ok {
		return lvl
	}
	return slog.LevelInfo
}

// isFileOutput 判断是否为文件输出
func isFileOutput(output string) bool {
	return output != OutputStdout && output != OutputStderr && output != ""
}

// EnsureOutputDir 确保日志文件的目录存在
func EnsureOutputDir(output string) error {
	if !isFileOutput(output) {
		return nil
	}
	return os.MkdirAll(filepath.Dir(output), 0o750)
}
