package cli

import (
	"context"
	"log/slog"
	"strings"
	"unicode"
)

// startupLogMessage 结构化启动日志的固定消息文案
const startupLogMessage = "server started"

// Log 使用全局默认 slog.Logger 以单条 INFO 结构化日志输出启动信息。
// 调用前应先完成日志初始化并调用 slog.SetDefault。
func (s *Startup) Log() {
	s.LogWith(slog.Default())
}

// LogWith 使用指定的 slog.Logger 以单条 INFO 结构化日志输出启动信息。
// 当 logger 为 nil 时回退使用 slog.Default()。
func (s *Startup) LogWith(logger *slog.Logger) {
	if logger == nil {
		logger = slog.Default()
	}
	logger.LogAttrs(context.Background(), slog.LevelInfo, startupLogMessage, s.Attrs()...)
}

// Attrs 将启动信息转换为结构化的 slog.Attr 切片，便于以日志形式输出。
// 包含 app、version、已脱敏的 command、各 Section 分组及 endpoints 分组；
// Section 标题、配置项键名和端点名称会自动规整为 snake_case。
func (s *Startup) Attrs() []slog.Attr {
	attrs := make([]slog.Attr, 0, 3+len(s.sections)+1)
	if app := s.appName(); app != "" {
		attrs = append(attrs, slog.String("app", app))
	}
	if s.version != "" {
		attrs = append(attrs, slog.String("version", s.version))
	}
	if fullCmd := getFullCommand(); fullCmd != "" {
		attrs = append(attrs, slog.String("command", fullCmd))
	}

	for _, section := range s.sections {
		if attr, ok := buildSectionAttr(section); ok {
			attrs = append(attrs, attr)
		}
	}

	if attr, ok := buildEndpointsAttr(s.endpoints); ok {
		attrs = append(attrs, attr)
	}

	return attrs
}

// appName 返回用于结构化日志的应用短名，优先使用适配器实现的 AppNamer 接口。
func (s *Startup) appName() string {
	if namer, ok := s.adapter.(AppNamer); ok {
		if name := namer.GetAppName(); name != "" {
			return name
		}
	}
	return s.name
}

// buildSectionAttr 将 Section 转换为 slog 分组属性。
func buildSectionAttr(section *Section) (slog.Attr, bool) {
	if section == nil || len(section.Items) == 0 {
		return slog.Attr{}, false
	}

	items := make([]slog.Attr, 0, len(section.Items))
	for _, item := range section.Items {
		key := normalizeKey(item.Key)
		if key == "" {
			continue
		}
		items = append(items, slog.Any(key, item.Value))
	}
	if len(items) == 0 {
		return slog.Attr{}, false
	}

	groupKey := normalizeKey(section.Title)
	if groupKey == "" {
		groupKey = "section"
	}
	return slog.GroupAttrs(groupKey, items...), true
}

// buildEndpointsAttr 将服务端点列表转换为 endpoints 分组属性。
func buildEndpointsAttr(endpoints []Endpoint) (slog.Attr, bool) {
	if len(endpoints) == 0 {
		return slog.Attr{}, false
	}

	items := make([]slog.Attr, 0, len(endpoints))
	for _, ep := range endpoints {
		key := normalizeKey(ep.Name)
		if key == "" {
			continue
		}
		items = append(items, slog.String(key, ep.URL))
	}
	if len(items) == 0 {
		return slog.Attr{}, false
	}
	return slog.GroupAttrs("endpoints", items...), true
}

// normalizeKey 将展示用标签名规整为小写 snake_case 键名，
// 保留字母与数字（含非 ASCII 文字），并将连续分隔符折叠为单个下划线。
func normalizeKey(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))

	needSep := false
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if needSep && b.Len() > 0 {
				b.WriteByte('_')
			}
			b.WriteRune(unicode.ToLower(r))
			needSep = false
			continue
		}
		needSep = true
	}

	return b.String()
}
