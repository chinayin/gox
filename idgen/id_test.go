package idgen

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/chinayin/gox/idgen/snowflake"
)

func TestID_Int64(t *testing.T) {
	id := NewID(1234567890, "1234567890", nil)

	if got := id.Int64(); got != 1234567890 {
		t.Errorf("ID.Int64() = %v, want %v", got, 1234567890)
	}
}

func TestID_String(t *testing.T) {
	id := NewID(1234567890, "1234567890", nil)

	if got := id.String(); got != "1234567890" {
		t.Errorf("ID.String() = %v, want %v", got, "1234567890")
	}
}

func TestID_IsZero(t *testing.T) {
	tests := []struct {
		name string
		id   ID
		want bool
	}{
		{
			name: "zero value",
			id:   ID{},
			want: true,
		},
		{
			name: "non-zero int",
			id:   NewID(1, "", nil),
			want: false,
		},
		{
			name: "non-zero string",
			id:   NewID(0, "abc", nil),
			want: false,
		},
		{
			name: "both non-zero",
			id:   NewID(1, "1", nil),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.id.IsZero(); got != tt.want {
				t.Errorf("ID.IsZero() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestID_Unwrap(t *testing.T) {
	// Test with snowflake.ID
	node, err := snowflake.NewNode(1)
	if err != nil {
		t.Fatalf("failed to create snowflake node: %v", err)
	}

	sf := node.Generate()
	id := NewID(sf.Int64(), sf.String(), sf)

	unwrapped := id.Unwrap()
	if unwrapped == nil {
		t.Fatal("ID.Unwrap() returned nil")
	}

	sfID, ok := unwrapped.(snowflake.ID)
	if !ok {
		t.Fatalf("ID.Unwrap() type assertion failed, got %T", unwrapped)
	}

	if sfID.Int64() != sf.Int64() {
		t.Errorf("unwrapped ID = %v, want %v", sfID.Int64(), sf.Int64())
	}

	// Verify we can access snowflake-specific methods
	if sfID.Time() <= 0 {
		t.Error("snowflake Time() should return positive value")
	}
	if sfID.Node() != 1 {
		t.Errorf("snowflake Node() = %v, want 1", sfID.Node())
	}
}

func TestID_Unwrap_Nil(t *testing.T) {
	id := NewID(0, "", nil)

	if got := id.Unwrap(); got != nil {
		t.Errorf("ID.Unwrap() = %v, want nil", got)
	}
}

func TestID_JSON(t *testing.T) {
	type dto struct {
		ID ID `json:"id"`
	}

	t.Run("marshal and unmarshal numeric ID as string", func(t *testing.T) {
		in := dto{ID: NewID(1234567890123456789, "1234567890123456789", nil)}
		data, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("json.Marshal() error = %v", err)
		}
		if got, want := string(data), `{"id":"1234567890123456789"}`; got != want {
			t.Fatalf("json.Marshal() = %s, want %s", got, want)
		}

		var out dto
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		if out.ID.Int64() != 1234567890123456789 || out.ID.String() != "1234567890123456789" {
			t.Fatalf("unmarshaled ID = (%d, %q), want (1234567890123456789, \"1234567890123456789\")", out.ID.Int64(), out.ID.String())
		}
	})

	t.Run("unmarshal json number and null and string-only ID", func(t *testing.T) {
		var numDTO dto
		if err := json.Unmarshal([]byte(`{"id":98765}`), &numDTO); err != nil {
			t.Fatalf("unmarshal number error = %v", err)
		}
		if numDTO.ID.Int64() != 98765 || numDTO.ID.String() != "98765" {
			t.Fatalf("numDTO.ID = (%d, %q)", numDTO.ID.Int64(), numDTO.ID.String())
		}

		var nullDTO dto
		nullDTO.ID = NewID(1, "1", nil)
		if err := json.Unmarshal([]byte(`{"id":null}`), &nullDTO); err != nil {
			t.Fatalf("unmarshal null error = %v", err)
		}
		if !nullDTO.ID.IsZero() {
			t.Fatalf("nullDTO.ID should be zero, got (%d, %q)", nullDTO.ID.Int64(), nullDTO.ID.String())
		}

		var uuidDTO dto
		if err := json.Unmarshal([]byte(`{"id":"550e8400-e29b-41d4-a716-446655440000"}`), &uuidDTO); err != nil {
			t.Fatalf("unmarshal uuid error = %v", err)
		}
		if uuidDTO.ID.Int64() != 0 || uuidDTO.ID.String() != "550e8400-e29b-41d4-a716-446655440000" {
			t.Fatalf("uuidDTO.ID = (%d, %q)", uuidDTO.ID.Int64(), uuidDTO.ID.String())
		}
	})

	t.Run("unmarshal invalid json", func(t *testing.T) {
		var out ID
		if err := out.UnmarshalJSON([]byte(`true`)); err == nil {
			t.Fatal("expected error for boolean JSON value")
		}
	})
}

func TestID_TextAndSQL(t *testing.T) {
	id := NewID(42, "", nil)
	text, err := id.MarshalText()
	if err != nil || string(text) != "42" {
		t.Fatalf("MarshalText() = (%q, %v), want (\"42\", nil)", string(text), err)
	}

	var decoded ID
	if err := decoded.UnmarshalText([]byte("42")); err != nil {
		t.Fatalf("UnmarshalText() error = %v", err)
	}
	if decoded.Int64() != 42 || decoded.String() != "42" {
		t.Fatalf("decoded = (%d, %q)", decoded.Int64(), decoded.String())
	}

	val, err := decoded.Value()
	if err != nil || val != int64(42) {
		t.Fatalf("Value() = (%#v, %v), want (int64(42), nil)", val, err)
	}

	strID := NewID(0, "abc-123", nil)
	strVal, err := strID.Value()
	if err != nil || strVal != "abc-123" {
		t.Fatalf("Value() for string ID = (%#v, %v), want (\"abc-123\", nil)", strVal, err)
	}

	tests := []struct {
		name    string
		src     any
		wantInt int64
		wantStr string
		wantErr bool
	}{
		{name: "nil", src: nil, wantInt: 0, wantStr: ""},
		{name: "int64", src: int64(99), wantInt: 99, wantStr: "99"},
		{name: "uint64 valid", src: uint64(100), wantInt: 100, wantStr: "100"},
		{name: "uint64 overflow", src: uint64(math.MaxInt64) + 1, wantErr: true},
		{name: "string", src: "777", wantInt: 777, wantStr: "777"},
		{name: "bytes", src: []byte("888"), wantInt: 888, wantStr: "888"},
		{name: "unsupported", src: 3.14, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got ID
			err := got.Scan(tt.src)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Scan() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && (got.Int64() != tt.wantInt || got.String() != tt.wantStr) {
				t.Fatalf("Scan() = (%d, %q), want (%d, %q)", got.Int64(), got.String(), tt.wantInt, tt.wantStr)
			}
		})
	}
}
