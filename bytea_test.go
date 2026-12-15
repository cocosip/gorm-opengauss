package opengauss

import (
	"bytes"
	"strings"
	"testing"
)

func TestByteaValue(t *testing.T) {
	cases := []struct {
		name  string
		value Bytea
		want  interface{}
	}{
		{name: "nil is NULL", value: nil, want: nil},
		{name: "empty is empty", value: Bytea{}, want: `\x`},
		{name: "binary", value: Bytea{0x00, 0xff, 0x41}, want: `\x00ff41`},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := testCase.value.Value()
			if err != nil {
				t.Fatalf("Value: %v", err)
			}
			if got != testCase.want {
				t.Fatalf("Value() = %#v, want %#v", got, testCase.want)
			}
		})
	}
}

func TestByteaScan(t *testing.T) {
	cases := []struct {
		name    string
		src     interface{}
		want    Bytea
		wantErr bool
	}{
		{name: "nil", src: nil, want: nil},
		{name: "typed nil bytes", src: []byte(nil), want: nil},
		{name: "empty bytes", src: []byte{}, want: Bytea{}},
		{name: "decoded bytes", src: []byte{0x00, 0xff}, want: Bytea{0x00, 0xff}},
		{name: "hex text", src: `\x00ff41`, want: Bytea{0x00, 0xff, 0x41}},
		{name: "upper hex marker", src: `\X41`, want: Bytea{'A'}},
		{name: "plain text passes through", src: "abc", want: Bytea("abc")},
		{name: "invalid hex", src: `\xzz`, wantErr: true},
		{name: "unsupported type", src: 42, wantErr: true},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var value Bytea
			err := value.Scan(testCase.src)
			if testCase.wantErr {
				if err == nil {
					t.Fatalf("Scan(%#v) returned no error", testCase.src)
				}
				return
			}
			if err != nil {
				t.Fatalf("Scan(%#v): %v", testCase.src, err)
			}
			if !bytes.Equal(value, testCase.want) {
				t.Fatalf("Scan(%#v) = % x, want % x", testCase.src, value, testCase.want)
			}
			if testCase.name == "empty bytes" && value == nil {
				t.Fatal("Scan([]byte{}) collapsed an empty bytea into NULL")
			}
		})
	}
}

func TestByteaRoundTrip(t *testing.T) {
	original := Bytea{0x00, 0x01, 0x5c, 0x78, 0xff}
	encoded, err := original.Value()
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if text, ok := encoded.(string); !ok || !strings.HasPrefix(text, `\x`) {
		t.Fatalf("Value() = %#v, want \\x-prefixed text", encoded)
	}

	var decoded Bytea
	if err := decoded.Scan(encoded); err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if !bytes.Equal(decoded, original) {
		t.Fatalf("round trip = % x, want % x", decoded, original)
	}
}
