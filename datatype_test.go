package opengauss

import (
	"testing"
	"time"
)

// dataTypes exercises every branch of DataTypeOf.
type dataTypes struct {
	ID        uint64 `gorm:"primaryKey"`
	Count     int
	Small     int8
	Medium    int16
	Wide      int32
	Huge      int64
	USmall    uint8
	UMedium   uint16
	UWide     uint32
	UHuge     uint64
	Ratio     float32
	Amount    float64
	Exact     float64 `gorm:"precision:12;scale:4"`
	Sized     string  `gorm:"size:50"`
	Unlimited string
	Flag      bool
	At        time.Time
	AtMilli   time.Time `gorm:"precision:3"`
	Raw       []byte
	Tagged    string `gorm:"type:nvarchar2(20)"`
	Payload   Bytea
}

func TestDataTypeOf(t *testing.T) {
	dialector := &Dialector{Config: &Config{}}
	parsed := requireSchema(t, &dataTypes{})

	cases := []struct {
		field string
		want  string
	}{
		{"ID", "bigserial"},
		{"Count", "bigint"},
		{"Small", "smallint"},
		{"Medium", "smallint"},
		{"Wide", "integer"},
		{"Huge", "bigint"},
		{"USmall", "smallint"},
		{"UMedium", "integer"},
		{"UWide", "bigint"},
		{"UHuge", "numeric(20,0)"},
		{"Ratio", "double precision"},
		{"Amount", "double precision"},
		{"Exact", "numeric(12,4)"},
		{"Sized", "varchar(50)"},
		{"Unlimited", "text"},
		{"Flag", "boolean"},
		{"At", "timestamptz(6)"},
		{"AtMilli", "timestamptz(3)"},
		{"Raw", "bytea"},
		{"Tagged", "nvarchar2(20)"},
		{"Payload", "bytea"},
	}

	for _, testCase := range cases {
		field := parsed.LookUpField(testCase.field)
		if field == nil {
			t.Fatalf("field %q is missing from the schema", testCase.field)
		}
		if got := dialector.DataTypeOf(field); got != testCase.want {
			t.Fatalf("DataTypeOf(%s) = %q, want %q", testCase.field, got, testCase.want)
		}
	}
}

func TestDataTypeOfDefaults(t *testing.T) {
	precision := 3
	dialector := &Dialector{Config: &Config{
		DefaultStringSize:        255,
		DefaultDatetimePrecision: &precision,
	}}
	parsed := requireSchema(t, &dataTypes{})

	if got := dialector.DataTypeOf(parsed.LookUpField("Unlimited")); got != "varchar(255)" {
		t.Fatalf("DefaultStringSize was not applied: %q", got)
	}
	// A field-level precision still wins over the dialector default.
	if got := dialector.DataTypeOf(parsed.LookUpField("AtMilli")); got != "timestamptz(3)" {
		t.Fatalf("field precision was not honored: %q", got)
	}
	dialector.Config.DisableDatetimePrecision = true
	if got := dialector.DataTypeOf(parsed.LookUpField("At")); got != "timestamptz" {
		t.Fatalf("DisableDatetimePrecision was not applied: %q", got)
	}
}

func TestAutoIncrementFallbackForUnsigned64(t *testing.T) {
	type key struct {
		ID uint64 `gorm:"primaryKey;autoIncrement"`
	}
	parsed := requireSchema(t, &key{})
	dialector := &Dialector{Config: &Config{}}

	if got := dialector.DataTypeOf(parsed.LookUpField("ID")); got != "bigserial" {
		t.Fatalf("uint64 key = %q, want bigserial (serial columns cap at 2^63-1)", got)
	}
}
