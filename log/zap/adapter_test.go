package zap

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chinayin/gox/log"
	"go.uber.org/zap/zapcore"
)

func TestNewHandler(t *testing.T) {
	tests := []struct {
		name    string
		opts    log.Options
		wantErr bool
	}{
		{
			name: "default options",
			opts: log.DefaultOptions(),
		},
		{
			name: "json format",
			opts: log.Options{
				Level:  log.LevelInfo,
				Format: log.FormatJSON,
				Output: log.OutputStdout,
			},
		},
		{
			name: "console format",
			opts: log.Options{
				Level:  log.LevelDebug,
				Format: log.FormatConsole,
				Output: log.OutputStdout,
			},
		},
		{
			name: "stderr output",
			opts: log.Options{
				Level:  log.LevelInfo,
				Format: log.FormatJSON,
				Output: log.OutputStderr,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handler, err := NewHandler(tt.opts)
			if (err != nil) != tt.wantErr {
				t.Errorf("NewHandler() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if handler == nil {
				t.Error("NewHandler() returned nil")
			}
		})
	}
}

func TestNew(t *testing.T) {
	logger, err := New(log.Options{
		Level:  log.LevelInfo,
		Format: log.FormatConsole,
		Output: log.OutputStdout,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	if logger == nil {
		t.Fatal("New() returned nil logger")
	}

	// Test logging
	logger.Info("test message", "key", "value")
}

func TestParseLevel(t *testing.T) {
	tests := []struct {
		input    string
		expected zapcore.Level
	}{
		{"debug", zapcore.DebugLevel},
		{"DEBUG", zapcore.DebugLevel},
		{"info", zapcore.InfoLevel},
		{" INFO ", zapcore.InfoLevel},
		{"warn", zapcore.WarnLevel},
		{"WARN", zapcore.WarnLevel},
		{"error", zapcore.ErrorLevel},
		{"ERROR", zapcore.ErrorLevel},
		{"invalid", zapcore.InfoLevel}, // default
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			result := parseLevel(tt.input)
			if result != tt.expected {
				t.Errorf("parseLevel(%q) = %v, want %v", tt.input, result, tt.expected)
			}
		})
	}
}

func TestEnsureOutputDir(t *testing.T) {
	tests := []struct {
		name      string
		output    string
		shouldErr bool
	}{
		{
			name:      "stdout",
			output:    log.OutputStdout,
			shouldErr: false,
		},
		{
			name:      "stderr",
			output:    log.OutputStderr,
			shouldErr: false,
		},
		{
			name:      "file with nested dirs",
			output:    t.TempDir() + "/logs/app/test.log",
			shouldErr: false,
		},
		{
			name:      "current dir",
			output:    "test.log",
			shouldErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := log.EnsureOutputDir(tt.output)
			if (err != nil) != tt.shouldErr {
				t.Errorf("expected error: %v, got: %v", tt.shouldErr, err)
			}
		})
	}
}

func TestNewHandler_WithFileOutput(t *testing.T) {
	tmpDir := t.TempDir()
	logFile := tmpDir + "/logs/nested/app.log"

	opts := log.Options{
		Level:  log.LevelInfo,
		Format: log.FormatJSON,
		Output: logFile,
	}

	handler, err := NewHandler(opts)
	if err != nil {
		t.Fatalf("failed to create handler: %v", err)
	}

	if handler == nil {
		t.Fatal("handler should not be nil")
	}

	// 验证目录已创建
	dirPath := tmpDir + "/logs/nested"
	if info, err := os.Stat(dirPath); err != nil {
		t.Errorf("directory should be created: %v", err)
	} else if !info.IsDir() {
		t.Errorf("%s should be a directory", dirPath)
	}
}

func TestNewLogger_FileOutputAndClose(t *testing.T) {
	tmpDir := t.TempDir()
	logFile := tmpDir + "/zap/app.log"

	logger, err := NewLogger(log.Options{
		Level:     "DEBUG",
		Format:    "JSON",
		Output:    logFile,
		AddCaller: true,
	})
	if err != nil {
		t.Fatalf("NewLogger() error = %v", err)
	}

	logger.Debug("zap message", "k", "v")

	if err := logger.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}

	content, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !strings.Contains(string(content), `"msg":"zap message"`) {
		t.Errorf("expected JSON log message in file, got: %s", string(content))
	}
}

func TestNewLogger_StdoutClose(t *testing.T) {
	logger, err := NewLogger(log.DefaultOptions())
	if err != nil {
		t.Fatalf("NewLogger() error = %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Errorf("Close() on stdout should ignore ENOTTY/EINVAL, got: %v", err)
	}
}

func TestNewLogger_CallerFormatsAndContextAttrs(t *testing.T) {
	type ctxKey string
	const traceKey ctxKey = "trace_id"

	tests := []struct {
		name         string
		callerFormat string
		checkCaller  func(t *testing.T, caller string)
	}{
		{
			name:         "relative trims repo root",
			callerFormat: log.CallerRelative,
			checkCaller: func(t *testing.T, caller string) {
				if !strings.HasPrefix(caller, "log/zap/adapter_test.go:") {
					t.Errorf("caller = %q, want prefix log/zap/adapter_test.go:", caller)
				}
			},
		},
		{
			name:         "short keeps parent and file",
			callerFormat: log.CallerShort,
			checkCaller: func(t *testing.T, caller string) {
				if !strings.HasPrefix(caller, "zap/adapter_test.go:") {
					t.Errorf("caller = %q, want prefix zap/adapter_test.go:", caller)
				}
			},
		},
		{
			name:         "full keeps absolute path",
			callerFormat: log.CallerFull,
			checkCaller: func(t *testing.T, caller string) {
				if strings.HasPrefix(caller, "log/zap/") || !strings.Contains(caller, "/log/zap/adapter_test.go:") {
					t.Errorf("caller = %q, want full path containing /log/zap/adapter_test.go:", caller)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logFile := filepath.Join(t.TempDir(), tt.name+".log")
			logger, err := NewLogger(log.Options{
				Level:        log.LevelInfo,
				Format:       log.FormatJSON,
				Output:       logFile,
				AddCaller:    true,
				CallerFormat: tt.callerFormat,
				ContextAttrs: func(ctx context.Context) []slog.Attr {
					if tid, ok := ctx.Value(traceKey).(string); ok && tid != "" {
						return []slog.Attr{slog.String("trace_id", tid)}
					}
					return nil
				},
			})
			if err != nil {
				t.Fatalf("NewLogger() error = %v", err)
			}

			ctx := context.WithValue(context.Background(), traceKey, "trace-xyz")
			logger.InfoContext(ctx, "caller check")
			if err := logger.Close(); err != nil {
				t.Fatalf("Close() error = %v", err)
			}

			data, err := os.ReadFile(logFile)
			if err != nil {
				t.Fatalf("ReadFile() error = %v", err)
			}
			var rec struct {
				Caller  string `json:"caller"`
				TraceID string `json:"trace_id"`
			}
			if err := json.Unmarshal(data, &rec); err != nil {
				t.Fatalf("json.Unmarshal() error = %v, raw = %s", err, string(data))
			}
			tt.checkCaller(t, rec.Caller)
			if rec.TraceID != "trace-xyz" {
				t.Errorf("trace_id = %q, want trace-xyz", rec.TraceID)
			}
		})
	}
}
