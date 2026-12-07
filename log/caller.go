package log

import (
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
)

// CallerTrimmer 在初始化期预计算裁剪前缀，在热路径零正则地裁剪调用栈文件路径。
type CallerTrimmer struct {
	mode     string
	prefixes []string
}

// NormalizeCallerFormat 规范化 CallerFormat（大小写不敏感，留空或未知值默认返回 CallerRelative）。
func NormalizeCallerFormat(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case CallerShort:
		return CallerShort
	case CallerFull:
		return CallerFull
	default:
		return CallerRelative
	}
}

// NewCallerTrimmer 创建调用路径裁剪器，仅在初始化期执行一次模块路径与项目根目录探测。
func NewCallerTrimmer(mode, explicitPrefix string) *CallerTrimmer {
	normalized := NormalizeCallerFormat(mode)
	t := &CallerTrimmer{mode: normalized}
	if normalized != CallerRelative {
		return t
	}
	t.prefixes = detectCallerPrefixes(explicitPrefix)
	return t
}

// Trim 按配置模式裁剪源码文件路径，未命中前缀的第三方依赖或标准库路径保持原样。
func (t *CallerTrimmer) Trim(file string) string {
	if t == nil || file == "" || t.mode == CallerFull {
		return file
	}

	// 仅在包含反斜杠时转换，避免 Unix 热路径产生额外分配
	if strings.IndexByte(file, '\\') >= 0 {
		file = strings.ReplaceAll(file, "\\", "/")
	}

	if t.mode == CallerShort {
		return trimShortPath(file)
	}

	for _, prefix := range t.prefixes {
		if trimmed, ok := strings.CutPrefix(file, prefix); ok && trimmed != "" {
			return trimmed
		}
	}
	return file
}

// buildSourceReplacer 构造标准库 slog.HandlerOptions.ReplaceAttr 回调。
// 当未开启 AddCaller 或模式为 CallerFull 时返回 nil（零额外开销）。
func buildSourceReplacer(opts Options) func([]string, slog.Attr) slog.Attr {
	if !opts.AddCaller {
		return nil
	}
	mode := NormalizeCallerFormat(opts.CallerFormat)
	if mode == CallerFull {
		return nil
	}

	trimmer := NewCallerTrimmer(mode, opts.CallerPrefix)
	return func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) != 0 || a.Key != slog.SourceKey {
			return a
		}
		src, ok := a.Value.Any().(*slog.Source)
		if !ok || src == nil || src.File == "" {
			return a
		}
		// 复制后再改写 File，保持官方 *slog.Source 标准结构，避免原地污染共享对象
		cloned := *src
		cloned.File = trimmer.Trim(src.File)
		return slog.Any(slog.SourceKey, &cloned)
	}
}

func detectCallerPrefixes(explicitPrefix string) []string {
	var prefixes []string
	addPrefix := func(raw string) {
		p := normalizeDirPrefix(raw)
		if p != "" && !slices.Contains(prefixes, p) {
			prefixes = append(prefixes, p)
		}
	}

	// 1. 显式前缀优先（适合 monorepo 或自定义路径）
	addPrefix(explicitPrefix)

	// 2. 主模块路径（适配容器 -trimpath 构建）
	if info, ok := debug.ReadBuildInfo(); ok {
		mainPath := info.Main.Path
		if mainPath != "" && mainPath != "command-line-arguments" {
			addPrefix(mainPath)
		}
	}

	// 3. 本地开发与子目录测试：从 cwd 向上查找最近 go.mod 所在目录，避免按仓库名切片误裁第三方依赖
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		if modRoot := findModuleRoot(cwd); modRoot != "" {
			addPrefix(modRoot)
		}
		addPrefix(cwd)
	}

	return prefixes
}

func findModuleRoot(startDir string) string {
	dir := filepath.Clean(startDir)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func normalizeDirPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	slashed := strings.ReplaceAll(trimmed, "\\", "/")
	slashed = strings.TrimRight(slashed, "/")
	if slashed == "" {
		return ""
	}
	return slashed + "/"
}

// trimShortPath 仅保留最后两段（<parent_dir>/<filename>），零堆分配。
func trimShortPath(path string) string {
	idx := strings.LastIndexByte(path, '/')
	if idx <= 0 {
		return path
	}
	prev := strings.LastIndexByte(path[:idx], '/')
	if prev < 0 {
		return path
	}
	return path[prev+1:]
}
