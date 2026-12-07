package idgen

import (
	"bytes"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
)

// ID represents a unified ID type that wraps various ID implementations.
// It provides common accessors for int64 and string representations,
// while allowing access to the underlying implementation via Unwrap().
type ID struct {
	intVal int64
	strVal string
	raw    any
}

// Int64 returns the int64 representation of the ID.
// For some implementations (e.g., UUID), this may return 0.
func (id ID) Int64() int64 {
	return id.intVal
}

// String returns the string representation of the ID.
func (id ID) String() string {
	return id.strVal
}

// IsZero reports whether the ID is a zero value.
func (id ID) IsZero() bool {
	return id.intVal == 0 && id.strVal == ""
}

// Unwrap returns the underlying implementation-specific value.
// Use type assertion to access implementation-specific methods.
//
// Example (Snowflake):
//
//	if sf, ok := id.Unwrap().(snowflake.ID); ok {
//	    fmt.Println(sf.Time())   // timestamp in milliseconds
//	    fmt.Println(sf.Node())   // node ID
//	    fmt.Println(sf.Step())   // sequence number
//	    fmt.Println(sf.Base64()) // base64 encoding
//	}
func (id ID) Unwrap() any {
	return id.raw
}

// NewID creates a new ID with the given values.
// This is typically used by generator implementations.
func NewID(intVal int64, strVal string, raw any) ID {
	return ID{
		intVal: intVal,
		strVal: strVal,
		raw:    raw,
	}
}

func (id ID) textValue() string {
	if id.strVal != "" {
		return id.strVal
	}
	if id.intVal != 0 {
		return strconv.FormatInt(id.intVal, 10)
	}
	return ""
}

// MarshalText 将 ID 编码为文本格式。
func (id ID) MarshalText() ([]byte, error) {
	return []byte(id.textValue()), nil
}

// UnmarshalText 从文本解码 ID，若内容可解析为 int64 则同时填充数值表示。
func (id *ID) UnmarshalText(text []byte) error {
	s := string(text)
	if s == "" {
		*id = ID{}
		return nil
	}
	var intVal int64
	if parsed, err := strconv.ParseInt(s, 10, 64); err == nil {
		intVal = parsed
	}
	*id = ID{
		intVal: intVal,
		strVal: s,
	}
	return nil
}

// MarshalJSON 将 ID 序列化为 JSON 字符串，避免前端 JS 处理 int64 精度丢失。
func (id ID) MarshalJSON() ([]byte, error) {
	return json.Marshal(id.textValue())
}

// UnmarshalJSON 从 JSON 字符串、整数或 null 反序列化 ID。
func (id *ID) UnmarshalJSON(b []byte) error {
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*id = ID{}
		return nil
	}

	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return fmt.Errorf("idgen: unmarshal json string: %w", err)
		}
		return id.UnmarshalText([]byte(s))
	}

	parsed, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil {
		return fmt.Errorf("idgen: unmarshal json number %q: %w", string(trimmed), err)
	}
	*id = ID{
		intVal: parsed,
		strVal: strconv.FormatInt(parsed, 10),
	}
	return nil
}

// Value 实现 database/sql/driver.Valuer 接口。
// 优先返回 int64（数值型 ID 如 Snowflake），非数值 ID（如 UUID）返回 string。
func (id ID) Value() (driver.Value, error) {
	if id.intVal != 0 || id.strVal == "" {
		return id.intVal, nil
	}
	return id.strVal, nil
}

// Scan 实现 database/sql.Scanner 接口。
func (id *ID) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*id = ID{}
		return nil
	case int64:
		*id = ID{intVal: v, strVal: strconv.FormatInt(v, 10)}
		return nil
	case uint64:
		if v > math.MaxInt64 {
			return fmt.Errorf("idgen: scan uint64 %d overflows int64", v)
		}
		iv := int64(v)
		*id = ID{intVal: iv, strVal: strconv.FormatInt(iv, 10)}
		return nil
	case string:
		return id.UnmarshalText([]byte(v))
	case []byte:
		return id.UnmarshalText(v)
	default:
		return fmt.Errorf("idgen: unsupported scan type %T", src)
	}
}
