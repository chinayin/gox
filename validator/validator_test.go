package validator

import (
	"context"
	"errors"
	"sync"
	"testing"

	gvalidator "github.com/go-playground/validator/v10"
)

func TestNew_InvalidLocaleOptionPanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Error("expected New(WithLocale(\"fr\")) to panic on unsupported locale")
		}
	}()
	_ = New(WithLocale("fr"))
}

func TestValidator_SetLocale_Concurrent(t *testing.T) {
	v := New()

	type testStruct struct {
		Email string `validate:"required,email"`
	}

	var wg sync.WaitGroup
	for range 10 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = v.SetLocale("zh")
			_ = v.SetLocale("en")
		}()
		go func() {
			defer wg.Done()
			_ = v.Validate(testStruct{Email: "invalid"})
			_ = v.Locale()
			_ = v.Translator()
		}()
	}
	wg.Wait()
}

func TestValidator_SetLocale_SwitchTranslation(t *testing.T) {
	v := New()

	type testStruct struct {
		Email string `validate:"required,email"`
	}

	// 默认英文
	err := v.Validate(testStruct{Email: "bad"})
	if err == nil || !contains(err.Error(), "email") {
		t.Errorf("expected english message, got: %v", err)
	}

	// 切中文后翻译应生效（New 已注册全部语言，SetLocale 仅切换）
	if err := v.SetLocale("zh"); err != nil {
		t.Fatalf("SetLocale(zh) error = %v", err)
	}
	err = v.Validate(testStruct{Email: "bad"})
	if err == nil || !contains(err.Error(), "邮箱") {
		t.Errorf("expected chinese message, got: %v", err)
	}

	// 切回英文
	if err := v.SetLocale("en"); err != nil {
		t.Fatalf("SetLocale(en) error = %v", err)
	}
	err = v.Validate(testStruct{Email: "bad"})
	if err == nil || !contains(err.Error(), "email") {
		t.Errorf("expected english message after switching back, got: %v", err)
	}
}

func TestValidate_OfficialRules(t *testing.T) {
	tests := []struct {
		name    string
		data    any
		wantErr bool
	}{
		{
			name: "valid email",
			data: struct {
				Email string `validate:"required,email"`
			}{Email: "user@example.com"},
			wantErr: false,
		},
		{
			name: "invalid email",
			data: struct {
				Email string `validate:"required,email"`
			}{Email: "invalid-email"},
			wantErr: true,
		},
		{
			name: "valid port range",
			data: struct {
				Port int `validate:"required,min=1,max=65535"`
			}{Port: 8080},
			wantErr: false,
		},
		{
			name: "invalid port range",
			data: struct {
				Port int `validate:"required,min=1,max=65535"`
			}{Port: 70000},
			wantErr: true,
		},
		{
			name: "valid oneof",
			data: struct {
				Level string `validate:"oneof=debug info warn error"`
			}{Level: "info"},
			wantErr: false,
		},
		{
			name: "invalid oneof",
			data: struct {
				Level string `validate:"oneof=debug info warn error"`
			}{Level: "invalid"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.data)
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestNew(t *testing.T) {
	v1 := New()
	v2 := New()

	// 每次调用 New() 应该返回不同的实例
	if v1 == v2 {
		t.Error("New() should return different instances")
	}
}

func TestGlobal(t *testing.T) {
	v1 := Global()
	v2 := Global()

	// Global() 应该返回相同的实例
	if v1 != v2 {
		t.Error("Global() should return the same instance")
	}
}

func TestValidate_SnowflakeID(t *testing.T) {
	tests := []struct {
		name    string
		data    any
		wantErr bool
	}{
		{
			name: "valid snowflake id (int64)",
			data: struct {
				ID int64 `validate:"snowflake_id"`
			}{ID: 1234567890123456789},
			wantErr: false,
		},
		{
			name: "valid snowflake id (string)",
			data: struct {
				ID string `validate:"snowflake_id"`
			}{ID: "1234567890123456789"},
			wantErr: false,
		},
		{
			name: "invalid snowflake id (zero)",
			data: struct {
				ID int64 `validate:"snowflake_id"`
			}{ID: 0},
			wantErr: true,
		},
		{
			name: "invalid snowflake id (negative)",
			data: struct {
				ID int64 `validate:"snowflake_id"`
			}{ID: -1},
			wantErr: true,
		},
		{
			name: "invalid snowflake id (empty string)",
			data: struct {
				ID string `validate:"snowflake_id"`
			}{ID: ""},
			wantErr: true,
		},
		{
			name: "invalid snowflake id (non-numeric string)",
			data: struct {
				ID string `validate:"snowflake_id"`
			}{ID: "abc"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.data)
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestSetLocale(t *testing.T) {
	v := New()

	// 默认应该是英文
	if v.Locale() != "en" {
		t.Errorf("Default locale = %s, want en", v.Locale())
	}

	// 切换到中文
	if err := v.SetLocale("zh"); err != nil {
		t.Fatalf("SetLocale(zh) error = %v", err)
	}
	if v.Locale() != "zh" {
		t.Errorf("Locale = %s, want zh", v.Locale())
	}

	// 切换回英文
	if err := v.SetLocale("en"); err != nil {
		t.Fatalf("SetLocale(en) error = %v", err)
	}
	if v.Locale() != "en" {
		t.Errorf("Locale = %s, want en", v.Locale())
	}

	// 无效的 locale
	if err := v.SetLocale("invalid"); err == nil {
		t.Error("SetLocale(invalid) should return error")
	}
}

func TestWithLocale(t *testing.T) {
	v := New(WithLocale("zh"))
	if v.Locale() != "zh" {
		t.Errorf("Locale = %s, want zh", v.Locale())
	}
}

func TestTranslatedError(t *testing.T) {
	type TestStruct struct {
		Email string `validate:"required,email"`
	}

	tests := []struct {
		name   string
		locale string
		data   TestStruct
		want   string
	}{
		{
			name:   "english error",
			locale: "en",
			data:   TestStruct{Email: "invalid"},
			want:   "Email must be a valid email address",
		},
		{
			name:   "chinese error",
			locale: "zh",
			data:   TestStruct{Email: "invalid"},
			want:   "Email必须是一个有效的邮箱",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := New(WithLocale(tt.locale))
			err := v.Validate(tt.data)
			if err == nil {
				t.Fatal("Expected validation error")
			}

			// 检查错误消息是否包含预期的关键词
			errMsg := err.Error()
			if tt.locale == "en" && !contains(errMsg, "email") {
				t.Errorf("Error message = %s, should contain 'email'", errMsg)
			}
			if tt.locale == "zh" && !contains(errMsg, "邮箱") {
				t.Errorf("Error message = %s, should contain '邮箱'", errMsg)
			}
		})
	}
}

func TestTranslatedError_Unwrap(t *testing.T) {
	v := New()
	err := v.Validate(struct {
		Email string `validate:"required,email"`
	}{Email: "invalid"})
	if err == nil {
		t.Fatal("expected error")
	}

	var validationErrs gvalidator.ValidationErrors
	if !errors.As(err, &validationErrs) {
		t.Fatalf("errors.As(err, &ValidationErrors) = false, err = %T", err)
	}
	if len(validationErrs) != 1 || validationErrs[0].Field() != "Email" {
		t.Errorf("unexpected unwrapped validation errors: %+v", validationErrs)
	}
}

func TestWithTagName(t *testing.T) {
	type req struct {
		UserEmail string `json:"user_email,omitempty" validate:"required,email"`
		Ignored   string `json:"-" validate:"required"`
	}

	v := New(WithTagName("json"))
	err := v.Validate(req{UserEmail: "bad", Ignored: ""})
	if err == nil {
		t.Fatal("expected validation error")
	}

	var te *TranslatedError
	if !errors.As(err, &te) {
		t.Fatalf("expected *TranslatedError, got %T", err)
	}
	msgs := te.Errors()
	if len(msgs) != 2 {
		t.Fatalf("expected 2 errors, got %d: %v", len(msgs), msgs)
	}
	if !contains(msgs[0], "user_email") {
		t.Errorf("expected json tag name 'user_email' in %q", msgs[0])
	}
	if !contains(msgs[1], "Ignored") {
		t.Errorf("expected fallback Go field name 'Ignored' in %q", msgs[1])
	}
}

func TestValidator_ValidateVarAndCtx(t *testing.T) {
	v := New(WithLocale("zh"))

	if err := v.ValidateVar("bad-email", "email"); err == nil || !contains(err.Error(), "邮箱") {
		t.Errorf("ValidateVar() = %v, want translated chinese email error", err)
	}
	if err := v.ValidateVar("a@b.com", "email"); err != nil {
		t.Errorf("ValidateVar(valid) = %v, want nil", err)
	}

	type payload struct {
		Name string `validate:"required"`
	}
	if err := v.ValidateCtx(context.Background(), payload{}); err == nil {
		t.Error("ValidateCtx(empty) = nil, want error")
	}
	if err := v.ValidateCtx(context.Background(), payload{Name: "ok"}); err != nil {
		t.Errorf("ValidateCtx(valid) = %v, want nil", err)
	}
}

func contains(s, substr string) bool {
	return s != "" && substr != "" && (s == substr || len(s) >= len(substr) && (s[:len(substr)] == substr || s[len(s)-len(substr):] == substr || containsMiddle(s, substr)))
}

func containsMiddle(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
