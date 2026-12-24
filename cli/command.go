package cli

// CommandAdapter 命令行框架适配器接口
//
// 该接口用于从不同的命令行框架（如 cobra、flag 等）中提取信息，
// 以便在启动横幅中自动显示命令参数和配置。
type CommandAdapter interface {
	// GetName 获取应用名称
	GetName() string

	// GetVersion 获取应用版本
	GetVersion() string

	// GetFlags 获取所有命令行参数信息
	// 返回 map[string]FlagInfo，key 为参数名
	GetFlags() map[string]FlagInfo
}

// AppNamer 可选扩展接口，用于为结构化日志提供简短的应用标识名（如 cobra 的 cmd.Name()）。
// 当 CommandAdapter.GetName() 返回较长描述（如 cobra 的 cmd.Short）时，
// 实现此接口可让结构化日志中的 app 字段保持简短清晰，同时不影响 Banner 展示兼容。
type AppNamer interface {
	// GetAppName 获取简短应用名称
	GetAppName() string
}

// FlagInfo 命令行参数信息
type FlagInfo struct {
	Name         string // 参数名称
	Value        string // 当前值
	DefaultValue string // 默认值
	Usage        string // 参数说明
	Changed      bool   // 是否被用户修改（非默认值）
	Type         string // 参数类型：string/int/bool 等
}
