package log

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCallerTrimmer_Trim(t *testing.T) {
	t.Run("relative with explicit prefix and third-party safety", func(t *testing.T) {
		trimmer := &CallerTrimmer{
			mode: CallerRelative,
			prefixes: []string{
				"github.com/chinayin/svc/v2/",
				"/Users/dev/code/chinayin/svc/",
			},
		}

		tests := []struct {
			name string
			in   string
			want string
		}{
			{
				name: "trimpath module prefix",
				in:   "github.com/chinayin/svc/v2/internal/fetcher/fetcher.go",
				want: "internal/fetcher/fetcher.go",
			},
			{
				name: "local absolute path",
				in:   "/Users/dev/code/chinayin/svc/internal/fetcher/fetcher.go",
				want: "internal/fetcher/fetcher.go",
			},
			{
				name: "third party v2 dependency must not be trimmed",
				in:   "github.com/other/lib/v2/pkg/client.go",
				want: "github.com/other/lib/v2/pkg/client.go",
			},
			{
				name: "third party same repo name must not be trimmed",
				in:   "github.com/external/svc/pkg/helper.go",
				want: "github.com/external/svc/pkg/helper.go",
			},
			{
				name: "empty path",
				in:   "",
				want: "",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if got := trimmer.Trim(tt.in); got != tt.want {
					t.Errorf("Trim(%q) = %q, want %q", tt.in, got, tt.want)
				}
			})
		}
	})

	t.Run("short mode boundary cases", func(t *testing.T) {
		trimmer := NewCallerTrimmer(CallerShort, "")
		tests := []struct {
			name string
			in   string
			want string
		}{
			{name: "multi-level unix", in: "/a/b/internal/fetcher/fetcher.go", want: "fetcher/fetcher.go"},
			{name: "two segments", in: "fetcher/fetcher.go", want: "fetcher/fetcher.go"},
			{name: "single filename", in: "main.go", want: "main.go"},
			{name: "windows backslash", in: `C:\work\svc\internal\fetcher\fetcher.go`, want: "fetcher/fetcher.go"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if got := trimmer.Trim(tt.in); got != tt.want {
					t.Errorf("Trim(%q) = %q, want %q", tt.in, got, tt.want)
				}
			})
		}
	})

	t.Run("full mode untouched", func(t *testing.T) {
		trimmer := NewCallerTrimmer(CallerFull, "/Users/dev/")
		in := "/Users/dev/code/app/main.go"
		if got := trimmer.Trim(in); got != in {
			t.Errorf("Trim(%q) = %q, want %q", in, got, in)
		}
	})
}

func TestBuildSourceReplacer_NilFastPaths(t *testing.T) {
	if r := buildSourceReplacer(Options{AddCaller: false, CallerFormat: CallerRelative}); r != nil {
		t.Error("AddCaller=false should return nil ReplaceAttr")
	}
	if r := buildSourceReplacer(Options{AddCaller: true, CallerFormat: CallerFull}); r != nil {
		t.Error("CallerFormat=full should return nil ReplaceAttr")
	}
	if r := buildSourceReplacer(Options{AddCaller: true, CallerFormat: "FULL"}); r != nil {
		t.Error("CallerFormat=FULL (case-insensitive) should return nil ReplaceAttr")
	}
	if r := buildSourceReplacer(Options{AddCaller: true, CallerFormat: ""}); r == nil {
		t.Error("CallerFormat empty (defaults to relative) should return non-nil ReplaceAttr")
	}
}

func TestNew_CallerFormats_ConsoleAndJSON(t *testing.T) {
	t.Run("console relative trims repo root from subdirectory", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "console-relative.log")
		logger, err := New(Options{
			Level:        LevelInfo,
			Format:       FormatConsole,
			Output:       logFile,
			AddCaller:    true,
			CallerFormat: CallerRelative,
		})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		logger.Info("relative console")
		if err := logger.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		line := string(data)
		if !strings.Contains(line, "source=log/caller_test.go:") {
			t.Errorf("expected relative source=log/caller_test.go:<line>, got: %s", line)
		}
	})

	t.Run("json relative keeps official slog.Source schema", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "json-relative.log")
		logger, err := New(Options{
			Level:     LevelInfo,
			Format:    FormatJSON,
			Output:    logFile,
			AddCaller: true,
		})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		logger.Info("relative json")
		if err := logger.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}

		var rec struct {
			Msg    string `json:"msg"`
			Source struct {
				Function string `json:"function"`
				File     string `json:"file"`
				Line     int    `json:"line"`
			} `json:"source"`
		}
		if err := json.Unmarshal(data, &rec); err != nil {
			t.Fatalf("json.Unmarshal() error = %v, raw = %s", err, string(data))
		}
		if rec.Source.File != "log/caller_test.go" {
			t.Errorf("source.file = %q, want %q", rec.Source.File, "log/caller_test.go")
		}
		if rec.Source.Line <= 0 || rec.Source.Function == "" {
			t.Errorf("expected non-empty official slog.Source fields, got: %+v", rec.Source)
		}
	})

	t.Run("json short", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "json-short.log")
		logger, err := New(Options{
			Level:        LevelInfo,
			Format:       FormatJSON,
			Output:       logFile,
			AddCaller:    true,
			CallerFormat: CallerShort,
		})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		logger.Info("short json")
		if err := logger.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if !strings.Contains(string(data), `"file":"log/caller_test.go"`) {
			t.Errorf("expected short file in JSON, got: %s", string(data))
		}
	})

	t.Run("json full preserves absolute path", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "json-full.log")
		logger, err := New(Options{
			Level:        LevelInfo,
			Format:       FormatJSON,
			Output:       logFile,
			AddCaller:    true,
			CallerFormat: CallerFull,
		})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		logger.Info("full json")
		if err := logger.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		var rec struct {
			Source struct {
				File string `json:"file"`
			} `json:"source"`
		}
		if err := json.Unmarshal(data, &rec); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		if rec.Source.File == "log/caller_test.go" || !strings.HasSuffix(rec.Source.File, "/log/caller_test.go") {
			t.Errorf("expected full path ending with /log/caller_test.go, got: %q", rec.Source.File)
		}
	})

	t.Run("add caller false omits source", func(t *testing.T) {
		logFile := filepath.Join(t.TempDir(), "no-caller.log")
		logger, err := New(Options{
			Level:     LevelInfo,
			Format:    FormatJSON,
			Output:    logFile,
			AddCaller: false,
		})
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		logger.Info("no caller")
		if err := logger.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}

		data, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if strings.Contains(string(data), `"source"`) {
			t.Errorf("expected no source field when AddCaller=false, got: %s", string(data))
		}
	})
}

func TestContextAttrs(t *testing.T) {
	type ctxKey string
	const reqIDKey ctxKey = "request_id"

	logFile := filepath.Join(t.TempDir(), "ctx.log")
	logger, err := New(Options{
		Level:  LevelInfo,
		Format: FormatJSON,
		Output: logFile,
		ContextAttrs: func(ctx context.Context) []slog.Attr {
			if id, ok := ctx.Value(reqIDKey).(string); ok && id != "" {
				return []slog.Attr{slog.String("request_id", id)}
			}
			return nil
		},
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx := context.WithValue(context.Background(), reqIDKey, "req-12345")
	logger.With("component", "api").WithGroup("meta").InfoContext(ctx, "handled")
	if err := logger.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	text := string(data)
	if !strings.Contains(text, `"request_id":"req-12345"`) || !strings.Contains(text, `"component":"api"`) {
		t.Errorf("expected context attrs and with attrs in log, got: %s", text)
	}
}

func BenchmarkCallerTrimmer_Relative(b *testing.B) {
	trimmer := &CallerTrimmer{
		mode: CallerRelative,
		prefixes: []string{
			"github.com/chinayin/gox/",
			"/Users/dev/code/chinayin/gox/",
		},
	}
	path := "github.com/chinayin/gox/internal/fetcher/fetcher.go"
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = trimmer.Trim(path)
	}
}

func BenchmarkCallerTrimmer_Short(b *testing.B) {
	trimmer := NewCallerTrimmer(CallerShort, "")
	path := "/Users/dev/code/chinayin/gox/internal/fetcher/fetcher.go"
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = trimmer.Trim(path)
	}
}

// benchDiscardWriter 替代 io.Discard，避免 modernize 误将压测 Handler 替换为 slog.DiscardHandler。
type benchDiscardWriter struct{}

func (benchDiscardWriter) Write(p []byte) (int, error) {
	return len(p), nil
}

func BenchmarkLogger_CallerFormat(b *testing.B) {
	cases := []struct {
		name      string
		format    string
		addCaller bool
		mode      string
	}{
		{name: "json_no_caller", format: FormatJSON, addCaller: false},
		{name: "json_full", format: FormatJSON, addCaller: true, mode: CallerFull},
		{name: "json_relative", format: FormatJSON, addCaller: true, mode: CallerRelative},
		{name: "json_short", format: FormatJSON, addCaller: true, mode: CallerShort},
		{name: "console_full", format: FormatConsole, addCaller: true, mode: CallerFull},
		{name: "console_relative", format: FormatConsole, addCaller: true, mode: CallerRelative},
	}

	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			opts := Options{
				Level:        LevelInfo,
				Format:       tc.format,
				AddCaller:    tc.addCaller,
				CallerFormat: tc.mode,
			}
			handlerOpts := &slog.HandlerOptions{
				Level:       slog.LevelInfo,
				AddSource:   opts.AddCaller,
				ReplaceAttr: buildSourceReplacer(opts),
			}
			var h slog.Handler
			if tc.format == FormatJSON {
				h = slog.NewJSONHandler(benchDiscardWriter{}, handlerOpts)
			} else {
				h = slog.NewTextHandler(benchDiscardWriter{}, handlerOpts)
			}
			logger := slog.New(h)

			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				logger.Info("request handled", "user_id", 12345, "status", 200)
			}
		})
	}
}
