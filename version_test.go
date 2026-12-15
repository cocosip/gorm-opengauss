package opengauss

import "testing"

func TestParseServerVersion(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		wantString  string
		wantProduct string
	}{
		{name: "banner", raw: "(openGauss 7.0.0 build 2397a86f) compiled at 2026-09-24", wantString: "7.0.0", wantProduct: "openGauss"},
		{name: "release candidate", raw: "openGauss 6.0.0-RC1 build 1234", wantString: "6.0.0", wantProduct: "openGauss"},
		{name: "short form", raw: "7.0.0", wantString: "7.0.0"},
		{name: "two components", raw: "5.1", wantString: "5.1.0"},
		{name: "other product", raw: "MogDB 5.0.0 (openGauss fork)", wantString: "5.0.0", wantProduct: "MogDB"},
		{name: "product with digits", raw: "MogDB_2 5.0.0", wantString: "5.0.0", wantProduct: "MogDB_2"},
		{name: "single component", raw: "7", wantString: "7.0.0"},
		{name: "non-numeric component", raw: "7.x.1", wantString: "7.0.0"},
		{name: "overflowing component", raw: "99999999999999999999", wantString: ""},
		{name: "date is not a version", raw: "compiled at 2025-09-20", wantString: ""},
		{name: "unknown product with a date", raw: "openGauss unknown compiled at 2025-09-20", wantString: ""},
		{name: "empty", raw: "", wantString: ""},
		{name: "no release", raw: "openGauss", wantString: ""},
		{name: "no digits", raw: "seven", wantString: ""},
		{name: "product with punctuation", raw: "openGauss(x) 7.0.0", wantString: "7.0.0"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			version := parseServerVersion(testCase.raw)
			if got := version.String(); got != testCase.wantString {
				t.Fatalf("String() = %q, want %q", got, testCase.wantString)
			}
			if got := version.product; got != testCase.wantProduct {
				t.Fatalf("product = %q, want %q", got, testCase.wantProduct)
			}
			if version.raw != testCase.raw {
				t.Fatalf("raw = %q, want the input preserved", version.raw)
			}
		})
	}
}

func TestIsProductToken(t *testing.T) {
	cases := map[string]bool{
		"openGauss":  true,
		"MogDB_2":    true,
		"open-Gauss": true,
		"":           false,
		"7up":        false,
		"open Gauss": false,
	}
	for token, want := range cases {
		if got := isProductToken(token); got != want {
			t.Fatalf("isProductToken(%q) = %v, want %v", token, got, want)
		}
	}
}
