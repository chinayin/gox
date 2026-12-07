package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	kyaml "github.com/knadh/koanf/parsers/yaml"
)

// parseBytes 按指定格式解析原始配置字节为 map[string]any（保留全部键大小写）。
func parseBytes(data []byte, format Format) (map[string]any, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return map[string]any{}, nil
	}

	switch format {
	case "", FormatYAML:
		m, err := kyaml.Parser().Unmarshal(data)
		if err != nil {
			return nil, fmt.Errorf("%w: parse yaml: %w", ErrMergeFailed, err)
		}
		if m == nil {
			return map[string]any{}, nil
		}
		return m, nil
	case FormatJSON:
		return parseJSONWithNumber(data)
	default:
		return nil, fmt.Errorf("%w: unsupported format %q", ErrMergeFailed, format)
	}
}

// parseJSONWithNumber 使用标准库 encoding/json + UseNumber() 解析 JSON，避免大整数精度丢失。
func parseJSONWithNumber(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var out map[string]any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("%w: parse json: %w", ErrMergeFailed, err)
	}
	if out == nil {
		return map[string]any{}, nil
	}
	return out, nil
}

// detectFormatByPath 根据文件扩展名推断格式（.json -> FormatJSON，其余默认 FormatYAML）。
func detectFormatByPath(path string) Format {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return FormatJSON
	}
	return FormatYAML
}

// stripNilMapOverrides 递归过滤覆写层中值为 nil 且父层对应为 map 的节点，
// 防止 YAML 写空块（如 "server:"）或 null 意外抹平父层整棵子树。
func stripNilMapOverrides(incoming, existing map[string]any) map[string]any {
	if len(incoming) == 0 {
		return incoming
	}
	cleaned := make(map[string]any, len(incoming))
	for k, v := range incoming {
		prev, hasPrev := existing[k]
		prevMap, prevIsMap := prev.(map[string]any)

		if v == nil && hasPrev && prevIsMap {
			continue
		}
		if subIn, ok := v.(map[string]any); ok && hasPrev && prevIsMap {
			cleaned[k] = stripNilMapOverrides(subIn, prevMap)
			continue
		}
		cleaned[k] = v
	}
	return cleaned
}
