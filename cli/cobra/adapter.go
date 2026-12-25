// Package cobra provides a CommandAdapter implementation for spf13/cobra.
package cobra

import (
	"github.com/chinayin/gox/cli"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Adapter Cobra 命令适配器
type Adapter struct {
	cmd *cobra.Command
}

var (
	_ cli.CommandAdapter = (*Adapter)(nil)
	_ cli.AppNamer       = (*Adapter)(nil)
)

// NewAdapter 创建 Cobra 适配器。
// 传入当前执行的命令即可：名称与版本取自根命令，参数取自该命令。
func NewAdapter(cmd *cobra.Command) cli.CommandAdapter {
	return &Adapter{cmd: cmd}
}

// GetName 获取应用展示名称（优先根命令 Short，用于 Banner 标题展示）
func (a *Adapter) GetName() string {
	root := a.cmd.Root()
	if root.Short != "" {
		return root.Short
	}
	if name := root.Name(); name != "" {
		return name
	}
	if root.Use != "" {
		return root.Use
	}
	return "App"
}

// GetAppName 获取程序名（优先根命令名称，用于结构化日志的 app 字段）
func (a *Adapter) GetAppName() string {
	if name := a.cmd.Root().Name(); name != "" {
		return name
	}
	return a.GetName()
}

// GetVersion 获取应用版本（取自根命令）
func (a *Adapter) GetVersion() string {
	if version := a.cmd.Root().Version; version != "" {
		return version
	}
	return "unknown"
}

// GetFlags 获取所有命令行参数信息
func (a *Adapter) GetFlags() map[string]cli.FlagInfo {
	flags := make(map[string]cli.FlagInfo)

	a.cmd.Flags().VisitAll(func(f *pflag.Flag) {
		flags[f.Name] = cli.FlagInfo{
			Name:         f.Name,
			Value:        f.Value.String(),
			DefaultValue: f.DefValue,
			Usage:        f.Usage,
			Changed:      f.Changed,
			Type:         f.Value.Type(),
		}
	})

	return flags
}
