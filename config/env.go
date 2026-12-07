package config

import (
	"os"
	"strings"
)

const bootstrapEnvPrefix = "CONFIG_"

// isBootstrapEnvKey 判断环境变量名是否属于 gox/config 自身的引导配置（CONFIG_*）。
func isBootstrapEnvKey(key string) bool {
	return strings.HasPrefix(strings.ToUpper(key), bootstrapEnvPrefix)
}

// collectEnvOverrides 从进程环境变量提取可合并的配置树。
// - 始终跳过 CONFIG_* 引导变量，避免污染业务配置；
// - 配置了 prefix 时，仅读取带前缀的变量并按 delimiter 切分层级；
// - 未配置 prefix 时，仅允许覆盖基础配置树中已存在的叶子路径（防宿主机 PATH/HOME 污染）。
func collectEnvOverrides(environ []string, existing map[string]any, prefix, delimiter string) map[string]any {
	if delimiter == "" {
		delimiter = defaultEnvDelim
	}

	if prefix != "" {
		return collectPrefixedEnv(environ, existing, prefix, delimiter)
	}
	return collectMatchingLeafEnv(environ, existing, delimiter)
}

func collectPrefixedEnv(environ []string, existing map[string]any, prefix, delimiter string) map[string]any {
	upperPrefix := strings.ToUpper(strings.TrimRight(prefix, "_"))
	primaryPrefix := upperPrefix + delimiter
	fallbackPrefix := upperPrefix + "_"

	out := make(map[string]any)
	for _, entry := range environ {
		k, val, ok := strings.Cut(entry, "=")
		if !ok || isBootstrapEnvKey(k) {
			continue
		}
		upperKey := strings.ToUpper(k)
		rest, matched := stripEnvPrefix(upperKey, primaryPrefix, fallbackPrefix)
		if !matched || rest == "" {
			continue
		}

		segments := splitEnvSegments(rest, delimiter)
		if len(segments) == 0 {
			continue
		}
		aligned := alignPathCase(existing, segments)
		setNestedValue(out, aligned, val)
	}
	return out
}

func stripEnvPrefix(upperKey, primary, fallback string) (string, bool) {
	if rest, ok := strings.CutPrefix(upperKey, primary); ok {
		return rest, true
	}
	if primary != fallback {
		if rest, ok := strings.CutPrefix(upperKey, fallback); ok {
			return rest, true
		}
	}
	return "", false
}

// collectMatchingLeafEnv 在无前缀模式下，仅匹配基础配置树已存在的叶子路径（忽略大小写并还原原大小写）。
func collectMatchingLeafEnv(environ []string, existing map[string]any, delimiter string) map[string]any {
	if len(existing) == 0 {
		return nil
	}

	leafIndex := buildLeafEnvIndex(existing, delimiter)
	if len(leafIndex) == 0 {
		return nil
	}

	out := make(map[string]any)
	for _, entry := range environ {
		k, val, ok := strings.Cut(entry, "=")
		if !ok || isBootstrapEnvKey(k) {
			continue
		}
		if path, found := leafIndex[strings.ToUpper(k)]; found {
			setNestedValue(out, path, val)
		}
	}
	return out
}

// buildLeafEnvIndex 遍历现有配置树，生成 "UPPER_ENV_NAME" -> 原始路径切片 的索引。
func buildLeafEnvIndex(tree map[string]any, delimiter string) map[string][]string {
	index := make(map[string][]string)
	var walk func(node map[string]any, prefix []string)
	walk = func(node map[string]any, prefix []string) {
		for k, v := range node {
			path := make([]string, len(prefix)+1)
			copy(path, prefix)
			path[len(prefix)] = k

			if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
				walk(sub, path)
				continue
			}
			envKey := strings.ToUpper(strings.Join(path, delimiter))
			index[envKey] = path
		}
	}
	walk(tree, nil)
	return index
}

func splitEnvSegments(rest, delimiter string) []string {
	raw := strings.Split(rest, delimiter)
	segs := make([]string, 0, len(raw))
	for _, s := range raw {
		lower := strings.ToLower(strings.TrimSpace(s))
		if lower != "" {
			segs = append(segs, lower)
		}
	}
	return segs
}

// alignPathCase 将环境变量解析出的小写段对齐到现有配置树中对应键的原始大小写。
func alignPathCase(existing map[string]any, segments []string) []string {
	aligned := make([]string, len(segments))
	cur := existing
	for i, seg := range segments {
		if cur == nil {
			aligned[i] = seg
			continue
		}
		matchedKey, matchedVal, found := findKeyCaseInsensitive(cur, seg)
		if !found {
			aligned[i] = seg
			cur = nil
			continue
		}
		aligned[i] = matchedKey
		if sub, ok := matchedVal.(map[string]any); ok {
			cur = sub
		} else {
			cur = nil
		}
	}
	return aligned
}

func findKeyCaseInsensitive(m map[string]any, target string) (key string, val any, ok bool) {
	if v, exists := m[target]; exists {
		return target, v, true
	}
	for k, v := range m {
		if strings.EqualFold(k, target) {
			return k, v, true
		}
	}
	return "", nil, false
}

func setNestedValue(root map[string]any, path []string, val any) {
	cur := root
	for i := range len(path) - 1 {
		seg := path[i]
		next, ok := cur[seg].(map[string]any)
		if !ok {
			next = make(map[string]any)
			cur[seg] = next
		}
		cur = next
	}
	cur[path[len(path)-1]] = val
}

// currentEnviron 便于单元测试或默认加载读取环境变量。
func currentEnviron() []string {
	return os.Environ()
}
