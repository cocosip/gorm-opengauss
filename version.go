package opengauss

import (
	"strconv"
	"strings"
)

// serverVersion is the openGauss product version recorded at initialization.
//
// openGauss keeps a PostgreSQL-compatible server_version ("9.2.4" on 7.0), so
// the product release comes only from the SELECT version() banner or from a
// caller-supplied ServerVersion. The dialect records it for diagnostics; no
// generated SQL depends on it (design.md §9).
type serverVersion struct {
	product string
	major   int
	minor   int
	patch   int
	raw     string
	known   bool
}

// String renders the numeric release, for example "7.0.0", or "" when no
// release was recorded.
func (v serverVersion) String() string {
	if !v.known {
		return ""
	}
	parts := make([]string, 0, 3)
	parts = append(parts, strconv.Itoa(v.major), strconv.Itoa(v.minor), strconv.Itoa(v.patch))
	return strings.Join(parts, ".")
}

// parseServerVersion reads the product release from a version banner or from a
// short form such as "7.0.0". A missing component is zero; a release suffix
// such as "-RC1" or a build hash does not change the numbers. The raw input is
// always preserved so an unparsable string is recorded rather than lost.
func parseServerVersion(raw string) serverVersion {
	version := serverVersion{raw: raw}
	fields := strings.Fields(strings.TrimLeft(strings.TrimSpace(raw), "("))
	for i, field := range fields {
		if !startsWithDigit(field) {
			continue
		}
		version.major, version.minor, version.patch = parseVersionNumbers(field)
		version.known = true
		if i > 0 && isProductToken(fields[i-1]) {
			version.product = fields[i-1]
		}
		return version
	}
	return version
}

// parseVersionNumbers reads up to three dot-separated components, stopping at
// the first that does not start with a digit.
func parseVersionNumbers(token string) (major, minor, patch int) {
	parts := strings.SplitN(token, ".", 3)
	targets := []*int{&major, &minor, &patch}
	for i, part := range parts {
		digits := leadingDigits(part)
		if digits == "" {
			return major, minor, patch
		}
		value, err := strconv.Atoi(digits)
		if err != nil || value < 0 {
			return major, minor, patch
		}
		*targets[i] = value
	}
	return major, minor, patch
}

// leadingDigits returns the digit prefix of text.
func leadingDigits(text string) string {
	i := 0
	for i < len(text) && text[i] >= '0' && text[i] <= '9' {
		i++
	}
	return text[:i]
}

// startsWithDigit reports whether text begins with an ASCII digit.
func startsWithDigit(text string) bool {
	return text != "" && text[0] >= '0' && text[0] <= '9'
}

// isProductToken reports whether token can be a product name before a version.
func isProductToken(token string) bool {
	if token == "" || !isLetter(token[0]) {
		return false
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !isLetter(c) && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isLetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
