// Package zap provides a zap-based implementation of slog.Handler.
package zap

import (
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"syscall"

	"github.com/chinayin/gox/log"
	"go.uber.org/zap"
	"go.uber.org/zap/exp/zapslog"
	"go.uber.org/zap/zapcore"
)

// NewHandler 创建基于 zap 的 slog.Handler。
// 注意：若输出到文件，请优先使用 NewLogger 以便退出时调用 Close() 刷盘并释放文件句柄。
func NewHandler(opts log.Options) (slog.Handler, error) {
	handler, _, err := buildHandler(opts)
	if err != nil {
		return nil, err
	}
	return handler, nil
}

// NewLogger 创建带资源管理的 zap Logger，支持在退出时调用 Close() 执行 Sync 并关闭文件句柄。
func NewLogger(opts log.Options) (*log.Logger, error) {
	handler, closeFn, err := buildHandler(opts)
	if err != nil {
		return nil, err
	}
	return log.NewWithCloser(handler, closeFn), nil
}

// New 便捷函数：创建使用 zap 的 *slog.Logger。
// 如输出到文件，推荐使用 NewLogger 并调用 Close() 避免文件句柄泄漏。
func New(opts log.Options) (*slog.Logger, error) {
	handler, err := NewHandler(opts)
	if err != nil {
		return nil, err
	}
	return slog.New(handler), nil
}

func buildHandler(opts log.Options) (slog.Handler, func() error, error) {
	// 1. 选择编码器（大小写不敏感）并按 CallerFormat 对齐调用路径展示
	var encoder zapcore.Encoder
	if strings.EqualFold(strings.TrimSpace(opts.Format), log.FormatJSON) {
		encCfg := zap.NewProductionEncoderConfig()
		encCfg.EncodeCaller = buildCallerEncoder(opts)
		encoder = zapcore.NewJSONEncoder(encCfg)
	} else {
		encCfg := zap.NewDevelopmentEncoderConfig()
		encCfg.EncodeCaller = buildCallerEncoder(opts)
		encoder = zapcore.NewConsoleEncoder(encCfg)
	}

	// 2. 打开输出目标并保留句柄关闭函数
	output := opts.Output
	if output == "" {
		output = log.OutputStdout
	}
	if err := log.EnsureOutputDir(output); err != nil {
		return nil, nil, err
	}

	sink, closeOut, err := zap.Open(output)
	if err != nil {
		return nil, nil, err
	}

	// 3. 构建 zap core 与 logger
	core := zapcore.NewCore(encoder, sink, parseLevel(opts.Level))
	zapOpts := []zap.Option{
		zap.AddStacktrace(zapcore.ErrorLevel),
	}
	if opts.AddCaller {
		zapOpts = append(zapOpts, zap.AddCaller())
	}
	zapLogger := zap.New(core, zapOpts...)

	closeFn := func() error {
		syncErr := zapLogger.Sync()
		closeOut()
		// stdout/stderr 在部分终端或管道上调用 Sync 会返回 ENOTTY/EINVAL/EBADF，属于预期现象
		if isIgnorableSyncErr(syncErr) {
			return nil
		}
		return syncErr
	}

	var handler slog.Handler = zapslog.NewHandler(zapLogger.Core(), zapslog.WithCaller(opts.AddCaller))
	handler = log.WrapContextHandler(handler, opts.ContextAttrs)
	return handler, closeFn, nil
}

func buildCallerEncoder(opts log.Options) zapcore.CallerEncoder {
	mode := log.NormalizeCallerFormat(opts.CallerFormat)
	switch mode {
	case log.CallerFull:
		return zapcore.FullCallerEncoder
	case log.CallerShort:
		return zapcore.ShortCallerEncoder
	default:
		trimmer := log.NewCallerTrimmer(log.CallerRelative, opts.CallerPrefix)
		return func(caller zapcore.EntryCaller, enc zapcore.PrimitiveArrayEncoder) {
			if !caller.Defined {
				enc.AppendString("undefined")
				return
			}
			enc.AppendString(trimmer.Trim(caller.File) + ":" + strconv.Itoa(caller.Line))
		}
	}
}

func isIgnorableSyncErr(err error) bool {
	if err == nil {
		return true
	}
	return errors.Is(err, syscall.ENOTTY) || errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.EBADF)
}

// zapLevelMap 日志级别映射表
var zapLevelMap = map[string]zapcore.Level{
	log.LevelDebug: zapcore.DebugLevel,
	log.LevelInfo:  zapcore.InfoLevel,
	log.LevelWarn:  zapcore.WarnLevel,
	log.LevelError: zapcore.ErrorLevel,
}

// parseLevel 解析日志级别（大小写不敏感）
func parseLevel(level string) zapcore.Level {
	if lvl, ok := zapLevelMap[strings.ToLower(strings.TrimSpace(level))]; ok {
		return lvl
	}
	return zapcore.InfoLevel
}
