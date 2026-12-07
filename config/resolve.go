package config

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// reservedSchemes 保留协议清单：配置中出现这些 scheme 但未注册 Resolver 时必须 Fail-Fast，
// 防止因忘记导入驱动子模块而把 "${kms:...}" 原样当密码传给业务。
var reservedSchemes = map[string]struct{}{
	"kms":        {},
	"kms-cipher": {},
	"secretfile": {},
	"env":        {},
}

// sensitiveKeyWords 脱敏诊断输出（RenderRedacted）额外遮蔽的敏感字段名关键字。
var sensitiveKeyWords = []string{
	"token", "password", "passwd", "secret", "key", "auth", "credential", "dsn",
}

type resolveSession struct {
	resolvers     map[string]Resolver
	taintedPaths  map[string]struct{}
	taintedValues []string
}

func newResolveSession(resolvers []Resolver) *resolveSession {
	active := make(map[string]Resolver, len(resolvers))
	for _, r := range resolvers {
		if r == nil {
			continue
		}
		scheme := strings.ToLower(strings.TrimSpace(r.Scheme()))
		if scheme == "" {
			continue
		}
		if scoped, ok := r.(ScopedResolver); ok {
			active[scheme] = scoped.NewScope()
		} else {
			active[scheme] = r
		}
	}
	return &resolveSession{
		resolvers:    active,
		taintedPaths: make(map[string]struct{}),
	}
}

func (s *resolveSession) resolveMap(ctx context.Context, m map[string]any, prefix string) error {
	for k, v := range m {
		path := joinPath(prefix, k)
		resolved, err := s.resolveValue(ctx, v, path)
		if err != nil {
			return err
		}
		m[k] = resolved
	}
	return nil
}

func (s *resolveSession) resolveValue(ctx context.Context, v any, path string) (any, error) {
	switch typed := v.(type) {
	case string:
		return s.resolveString(ctx, typed, path)
	case map[string]any:
		if err := s.resolveMap(ctx, typed, path); err != nil {
			return nil, err
		}
		return typed, nil
	case []any:
		for i, elem := range typed {
			elemPath := path + "[" + strconv.Itoa(i) + "]"
			resolved, err := s.resolveValue(ctx, elem, elemPath)
			if err != nil {
				return nil, err
			}
			typed[i] = resolved
		}
		return typed, nil
	default:
		return v, nil
	}
}

// resolveString 单次从左到右扫描并替换字符串中的 ${<scheme>:<target>} 占位符。
// - 支持整值替换与 DSN/URL 内嵌多段拼接；
// - 支持 $$ 转义为字面量 $（如 $${kms:foo} -> ${kms:foo}）；
// - 无冒号的 ${VAR} 原样保留，不误伤业务模板；
// - 严禁对替换后的明文结果做二次递归展开，彻底防链式注入与循环引用。
func (s *resolveSession) resolveString(ctx context.Context, raw, path string) (string, error) {
	if !strings.Contains(raw, "$") {
		return raw, nil
	}

	var b strings.Builder
	b.Grow(len(raw))

	i := 0
	for i < len(raw) {
		if raw[i] != '$' {
			b.WriteByte(raw[i])
			i++
			continue
		}

		// 处理 $$ 转义
		if i+1 < len(raw) && raw[i+1] == '$' {
			b.WriteByte('$')
			i += 2
			continue
		}

		// 检查 ${...}
		if i+1 >= len(raw) || raw[i+1] != '{' {
			b.WriteByte('$')
			i++
			continue
		}

		end := strings.IndexByte(raw[i+2:], '}')
		if end < 0 {
			b.WriteString(raw[i:])
			break
		}

		expr := raw[i+2 : i+2+end]
		replacement, matched, err := s.evalPlaceholder(ctx, expr, path)
		if err != nil {
			return "", err
		}
		if matched {
			b.WriteString(replacement)
		} else {
			b.WriteString(raw[i : i+2+end+1])
		}
		i += 2 + end + 1
	}

	return b.String(), nil
}

func (s *resolveSession) evalPlaceholder(ctx context.Context, expr, path string) (value string, matched bool, err error) {
	scheme, target, hasColon := strings.Cut(expr, ":")
	if !hasColon || !isValidScheme(scheme) {
		return "", false, nil
	}

	resolver, ok := s.resolvers[scheme]
	if !ok {
		if _, reserved := reservedSchemes[scheme]; reserved {
			return "", false, fmt.Errorf("%w: scheme %q at %s", ErrResolverNotFound, scheme, path)
		}
		return "", false, nil
	}

	val, resolveErr := resolver.Resolve(ctx, target)
	if resolveErr != nil {
		return "", false, fmt.Errorf("%w: %s (scheme=%s): %w", ErrResolveFailed, path, scheme, resolveErr)
	}

	s.recordTaint(path, val)
	return val, true, nil
}

func (s *resolveSession) recordTaint(path, val string) {
	s.taintedPaths[path] = struct{}{}
	if len(val) >= 3 && !slices.Contains(s.taintedValues, val) {
		s.taintedValues = append(s.taintedValues, val)
	}
}

func isValidScheme(s string) bool {
	if s == "" || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// sanitizeError 对解码与业务校验错误执行明文脱敏，防止 mapstructure/validator 报错回显密钥值。
func sanitizeError(sentinel, err error, taintedValues []string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	// 去掉底层重复包裹的 sentinel 前缀，避免输出两遍 "gox/config: ..."
	prefix := sentinel.Error() + ": "
	msg = strings.TrimPrefix(msg, prefix)

	redacted := false
	for _, secret := range taintedValues {
		if strings.Contains(msg, secret) {
			msg = strings.ReplaceAll(msg, secret, maskedRedaction)
			redacted = true
		}
	}
	if redacted {
		return fmt.Errorf("%w: %s", sentinel, msg)
	}
	return err
}

// redactTree 深拷贝配置树并对 taintedPaths 与敏感键名进行遮蔽。
func redactTree(src map[string]any, taintedPaths map[string]struct{}) map[string]any {
	return redactMap(src, "", taintedPaths)
}

func redactMap(src map[string]any, prefix string, tainted map[string]struct{}) map[string]any {
	out := make(map[string]any, len(src))
	for k, v := range src {
		path := joinPath(prefix, k)
		if _, isTainted := tainted[path]; isTainted || isSensitiveKey(k) {
			out[k] = maskedRedaction
			continue
		}
		out[k] = redactValue(v, path, tainted)
	}
	return out
}

func redactValue(v any, path string, tainted map[string]struct{}) any {
	switch typed := v.(type) {
	case map[string]any:
		return redactMap(typed, path, tainted)
	case []any:
		cloned := make([]any, len(typed))
		for i, elem := range typed {
			elemPath := path + "[" + strconv.Itoa(i) + "]"
			if _, isTainted := tainted[elemPath]; isTainted {
				cloned[i] = maskedRedaction
				continue
			}
			cloned[i] = redactValue(elem, elemPath, tainted)
		}
		return cloned
	default:
		return v
	}
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(key)
	for _, kw := range sensitiveKeyWords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// cloneMapDeep 深拷贝 map[string]any 与嵌套 []any，确保对外返回的 Render 结果与内部隔离。
func cloneMapDeep(src map[string]any) map[string]any {
	if src == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(src))
	for k, v := range src {
		out[k] = cloneValueDeep(v)
	}
	return out
}

func cloneValueDeep(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneMapDeep(typed)
	case []any:
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = cloneValueDeep(elem)
		}
		return out
	default:
		return v
	}
}

// mergeTaintedMaps 合并两个 taint 记录集合。
func mergeTainted(dst, src *resolveSession) {
	if dst == nil || src == nil {
		return
	}
	maps.Copy(dst.taintedPaths, src.taintedPaths)
	for _, v := range src.taintedValues {
		if !slices.Contains(dst.taintedValues, v) {
			dst.taintedValues = append(dst.taintedValues, v)
		}
	}
}
