package validator

import (
	"reflect"
	"strings"
)

// Option 配置选项
type Option func(*Validator) error

// WithLocale 设置验证器的 locale（语言）
// 支持的 locale：
//   - "en" - English (default)
//   - "zh" - 简体中文
func WithLocale(locale string) Option {
	return func(v *Validator) error {
		return v.SetLocale(locale)
	}
}

// WithTagName 设置报错消息使用的结构体标签名（例如 "json"）。
// 提取标签主键（忽略 ",omitempty" 等后缀）；标签为 "-" 或空时回退为 Go 字段名。
func WithTagName(tag string) Option {
	return func(v *Validator) error {
		if tag == "" {
			return nil
		}
		v.validate.RegisterTagNameFunc(func(fld reflect.StructField) string {
			name, _, _ := strings.Cut(fld.Tag.Get(tag), ",")
			if name == "" || name == "-" {
				return fld.Name
			}
			return name
		})
		return nil
	}
}
