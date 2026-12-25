package cobra

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"

	"github.com/chinayin/gox/cli"
	"github.com/spf13/cobra"
)

func TestAdapter_GetName(t *testing.T) {
	tests := []struct {
		name     string
		cmdShort string
		cmdUse   string
		expected string
	}{
		{
			name:     "with short",
			cmdShort: "数据处理工具",
			expected: "数据处理工具",
		},
		{
			name:     "only use",
			cmdUse:   "myapp",
			expected: "myapp",
		},
		{
			name:     "only use with args",
			cmdUse:   "myapp [flags]",
			expected: "myapp",
		},
		{
			name:     "empty all",
			cmdShort: "",
			expected: "App",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{
				Use:   tt.cmdUse,
				Short: tt.cmdShort,
			}
			adapter := NewAdapter(cmd)

			result := adapter.GetName()
			if result != tt.expected {
				t.Errorf("expected %q, got %q", tt.expected, result)
			}
		})
	}
}

func TestAdapter_GetVersion(t *testing.T) {
	tests := []struct {
		name       string
		cmdVersion string
		expected   string
	}{
		{
			name:       "with version",
			cmdVersion: "1.0.0",
			expected:   "1.0.0",
		},
		{
			name:       "empty version",
			cmdVersion: "",
			expected:   "unknown",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{
				Version: tt.cmdVersion,
			}
			adapter := NewAdapter(cmd)

			result := adapter.GetVersion()
			if result != tt.expected {
				t.Errorf("expected %q, got %q", tt.expected, result)
			}
		})
	}
}

func TestAdapter_GetFlags(t *testing.T) {
	cmd := &cobra.Command{
		Use: "test",
	}

	var port int
	var debug bool
	var host string

	cmd.Flags().IntVarP(&port, "port", "p", 8080, "Server port")
	cmd.Flags().BoolVarP(&debug, "debug", "d", false, "Debug mode")
	cmd.Flags().StringVarP(&host, "host", "H", "localhost", "Server host")

	// 模拟用户修改了 port 和 debug
	_ = cmd.Flags().Set("port", "9000")
	_ = cmd.Flags().Set("debug", "true")

	adapter := NewAdapter(cmd)
	flags := adapter.GetFlags()

	// 检查 flag 数量
	if len(flags) != 3 {
		t.Errorf("expected 3 flags, got %d", len(flags))
	}

	// 检查 port flag
	portFlag, ok := flags["port"]
	if !ok {
		t.Error("port flag not found")
		return
	}
	if portFlag.Name != "port" {
		t.Errorf("expected name 'port', got %q", portFlag.Name)
	}
	if portFlag.Value != "9000" {
		t.Errorf("expected value '9000', got %q", portFlag.Value)
	}
	if portFlag.DefaultValue != "8080" {
		t.Errorf("expected default '8080', got %q", portFlag.DefaultValue)
	}
	if !portFlag.Changed {
		t.Error("expected Changed to be true")
	}
	if portFlag.Type != "int" {
		t.Errorf("expected type 'int', got %q", portFlag.Type)
	}

	// 检查 debug flag
	if debugFlag, ok := flags["debug"]; ok {
		if !debugFlag.Changed {
			t.Error("expected Changed to be true")
		}
		if debugFlag.Value != "true" {
			t.Errorf("expected value 'true', got %q", debugFlag.Value)
		}
	} else {
		t.Error("debug flag not found")
	}

	// 检查 host flag（未修改）
	if hostFlag, ok := flags["host"]; ok {
		if hostFlag.Changed {
			t.Error("expected Changed to be false")
		}
		if hostFlag.Value != "localhost" {
			t.Errorf("expected value 'localhost', got %q", hostFlag.Value)
		}
	} else {
		t.Error("host flag not found")
	}
}

func TestNewAdapter(t *testing.T) {
	cmd := &cobra.Command{
		Use:     "myapp",
		Short:   "My Application",
		Version: "1.0.0",
	}

	adapter := NewAdapter(cmd)
	if adapter == nil {
		t.Fatal("expected adapter to be non-nil")
	}

	// 验证 GetName 返回 Short
	if adapter.GetName() != "My Application" {
		t.Errorf("expected name 'My Application', got %q", adapter.GetName())
	}
	if adapter.GetVersion() != "1.0.0" {
		t.Errorf("expected version '1.0.0', got %q", adapter.GetVersion())
	}
}

func TestAdapter_GetAppName(t *testing.T) {
	tests := []struct {
		name     string
		cmdUse   string
		cmdShort string
		expected string
	}{
		{
			name:     "prefers cmd name over short",
			cmdUse:   "goproxy [flags]",
			cmdShort: "Minimal Go module proxy",
			expected: "goproxy",
		},
		{
			name:     "falls back to short when use is empty",
			cmdUse:   "",
			cmdShort: "My Application",
			expected: "My Application",
		},
		{
			name:     "falls back to default when both empty",
			cmdUse:   "",
			cmdShort: "",
			expected: "App",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := &cobra.Command{
				Use:   tt.cmdUse,
				Short: tt.cmdShort,
			}
			adapter := NewAdapter(cmd)
			namer, ok := adapter.(cli.AppNamer)
			if !ok {
				t.Fatal("expected cobra adapter to implement cli.AppNamer")
			}
			if got := namer.GetAppName(); got != tt.expected {
				t.Errorf("GetAppName() = %q, want %q", got, tt.expected)
			}
		})
	}
}

func TestNewStartupWithAdapter_LogUsesShortAppName(t *testing.T) {
	cmd := &cobra.Command{
		Use:     "goproxy",
		Short:   "Minimal Go module proxy for private GitLab SDKs and public modules",
		Version: "0.3.2",
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	cli.NewStartupWithAdapter(NewAdapter(cmd)).
		AddEndpoint("HTTP", ":8000").
		LogWith(logger)

	var record map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &record); err != nil {
		t.Fatalf("expected valid JSON output, err=%v, raw=%s", err, buf.String())
	}
	if record["app"] != "goproxy" {
		t.Errorf("app = %v, want goproxy", record["app"])
	}
	if record["version"] != "0.3.2" {
		t.Errorf("version = %v, want 0.3.2", record["version"])
	}
}

// 服务放在子命令（如 serve）里时，名称与版本仍取根命令，参数取当前子命令
func TestAdapter_SubcommandReportsProgram(t *testing.T) {
	tests := []struct {
		name    string
		startup func(cmd *cobra.Command) *cli.Startup
		wantApp string
	}{
		{
			name: "defaults to root command name",
			startup: func(cmd *cobra.Command) *cli.Startup {
				return cli.NewStartupWithAdapter(NewAdapter(cmd))
			},
			wantApp: "order-svc",
		},
		{
			name: "explicit name wins over adapter",
			startup: func(cmd *cobra.Command) *cli.Startup {
				return cli.NewStartup("order-worker", cmd.Root().Version).WithAdapter(NewAdapter(cmd))
			},
			wantApp: "order-worker",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&buf, nil))

			root := &cobra.Command{Use: "order-svc", Short: "Order service", Version: "1.2.3"}
			root.PersistentFlags().String("config", "config/config.yaml", "")
			serve := &cobra.Command{
				Use:   "serve",
				Short: "Run the server",
				RunE: func(cmd *cobra.Command, _ []string) error {
					if got := NewAdapter(cmd).GetName(); got != "Order service" {
						t.Errorf("GetName() = %q, want root Short", got)
					}
					tt.startup(cmd).AutoAddFlags("help", "version").LogWith(logger)
					return nil
				},
			}
			serve.Flags().String("addr", ":8000", "")
			root.AddCommand(serve)
			root.SetArgs([]string{"serve", "--config", "x.yaml", "--addr", ":9000"})
			if err := root.Execute(); err != nil {
				t.Fatalf("execute: %v", err)
			}

			var record struct {
				App        string            `json:"app"`
				Version    string            `json:"version"`
				Parameters map[string]string `json:"parameters"`
			}
			if err := json.Unmarshal(buf.Bytes(), &record); err != nil {
				t.Fatalf("expected valid JSON output, err=%v, raw=%s", err, buf.String())
			}
			if record.App != tt.wantApp {
				t.Errorf("app = %q, want %q", record.App, tt.wantApp)
			}
			if record.Version != "1.2.3" {
				t.Errorf("version = %q, want 1.2.3", record.Version)
			}
			if record.Parameters["config"] != "x.yaml" || record.Parameters["addr"] != ":9000" {
				t.Errorf("parameters = %v, want config and addr", record.Parameters)
			}
		})
	}
}
