package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"

	"github.com/go-viper/mapstructure/v2"
)

// DecodeMap 将配置子节 map 严格反序列化到目标结构体指针（支持 time.Duration、逗号切片与严格键校验）。
// 供 ProviderFactory / ResolverFactory 在解析 boot.yaml 对应区块时复用，避免子模块重复配置解码器。
func DecodeMap(raw map[string]any, target any) error {
	return decodeMapToStruct(raw, target, defaultTagName, true)
}

// decodeMapToStruct 使用严格 mapstructure/v2 配置将配置树解码到目标结构体指针。
// - ZeroFields: true，杜绝复用非零结构体时切片或字段残留脏值；
// - WeaklyTypedInput: false，杜绝 -1 溢出 MaxUint64、{} 转切片、bool 转 "1" 等隐蔽退化；
// - 显式组合 DecodeHook，精准支持 time.Duration、TextUnmarshaler、逗号切片与严格字符串标量转换。
func decodeMapToStruct(raw map[string]any, target any, tagName string, strictKeys bool) error {
	if err := validateTarget(target); err != nil {
		return err
	}

	// 解码前清零目标结构体，彻底消除复用非零结构体时未出现字段的残留脏数据
	reflect.ValueOf(target).Elem().SetZero()

	dc := &mapstructure.DecoderConfig{
		Result:           target,
		TagName:          tagName,
		ErrorUnused:      strictKeys,
		ZeroFields:       true,
		WeaklyTypedInput: false,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.TextUnmarshallerHookFunc(),
			mapstructure.StringToSliceHookFunc(","),
			stringToBasicScalarHookFunc(),
		),
	}

	decoder, err := mapstructure.NewDecoder(dc)
	if err != nil {
		return fmt.Errorf("%w: build decoder: %w", ErrUnmarshalFailed, err)
	}
	if err := decoder.Decode(raw); err != nil {
		return fmt.Errorf("%w: %w", ErrUnmarshalFailed, err)
	}
	return nil
}

func validateTarget(target any) error {
	if target == nil {
		return ErrInvalidTarget
	}
	rv := reflect.ValueOf(target)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return ErrInvalidTarget
	}
	return nil
}

// stringToBasicScalarHookFunc 将环境变量传入的 string 或 JSON UseNumber() 的 json.Number
// 严格转换为目标基础数值/布尔类型：拒绝 "" 静默转 0、拒绝负数转无符号整数。
func stringToBasicScalarHookFunc() mapstructure.DecodeHookFuncType {
	return func(from, to reflect.Type, data any) (any, error) {
		if num, ok := data.(json.Number); ok {
			return decodeJSONNumber(num, to.Kind())
		}
		if from.Kind() != reflect.String {
			return data, nil
		}
		s, ok := data.(string)
		if !ok {
			return data, nil
		}
		return parseStrictScalar(s, to.Kind())
	}
}

func decodeJSONNumber(num json.Number, kind reflect.Kind) (any, error) {
	if kind == reflect.Interface {
		if iv, err := num.Int64(); err == nil {
			return iv, nil
		}
		return num.Float64()
	}
	return parseStrictScalar(num.String(), kind)
}

func parseStrictScalar(s string, kind reflect.Kind) (any, error) {
	switch kind {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.ParseInt(s, 10, bitSizeForKind(kind))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.ParseUint(s, 10, bitSizeForKind(kind))
	case reflect.Float32, reflect.Float64:
		return strconv.ParseFloat(s, bitSizeForKind(kind))
	case reflect.Bool:
		return strconv.ParseBool(s)
	default:
		return s, nil
	}
}

func bitSizeForKind(k reflect.Kind) int {
	switch k {
	case reflect.Int8, reflect.Uint8:
		return 8
	case reflect.Int16, reflect.Uint16:
		return 16
	case reflect.Int32, reflect.Uint32, reflect.Float32:
		return 32
	default:
		return 64
	}
}
