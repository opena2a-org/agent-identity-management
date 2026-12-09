// Package atx makes the signed bytes of a JSON trust credential and verifies
// one. A JSON trust credential is the form an outside issuer signs and the
// server hands on; the binary credential of package atc is another form with
// its own verifier.
//
// SignedBytes is the one function that makes the bytes a credential is signed
// over. The verifier of this package calls it, and a signer must call it too,
// so the two cannot disagree about what was signed.
//
// Nothing in this package is called by a route, a handler or the start-up of
// the server.
package atx

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	infraatc "github.com/opena2a-org/agent-identity-management/apps/backend/internal/infrastructure/atc"
)

// errNumberRange is returned for a number that has no binary64 value.
var errNumberRange = errors.New("a number is beyond the binary64 range")

// appendCanonical appends the RFC 8785 (JSON Canonicalization Scheme) form of
// v to out. v is a value strictParse returns or the projection builds: nil,
// bool, string, json.Number, int64, []any or map[string]any. Strings are
// written by the server's one canonical string writer.
func appendCanonical(out []byte, v any) ([]byte, error) {
	switch t := v.(type) {
	case nil:
		return append(out, "null"...), nil
	case bool:
		return strconv.AppendBool(out, t), nil
	case string:
		return infraatc.AppendCanonicalString(out, t), nil
	case int64:
		return appendCanonicalNumber(out, json.Number(strconv.FormatInt(t, 10)))
	case json.Number:
		return appendCanonicalNumber(out, t)
	case []any:
		out = append(out, '[')
		for i, item := range t {
			if i > 0 {
				out = append(out, ',')
			}
			var err error
			if out, err = appendCanonical(out, item); err != nil {
				return nil, err
			}
		}
		return append(out, ']'), nil
	case map[string]any:
		names := make([]string, 0, len(t))
		for name := range t {
			names = append(names, name)
		}
		sort.Slice(names, func(i, j int) bool { return lessUTF16(names[i], names[j]) })
		out = append(out, '{')
		for i, name := range names {
			if i > 0 {
				out = append(out, ',')
			}
			out = append(infraatc.AppendCanonicalString(out, name), ':')
			var err error
			if out, err = appendCanonical(out, t[name]); err != nil {
				return nil, err
			}
		}
		return append(out, '}'), nil
	default:
		return nil, fmt.Errorf("a value of type %T has no canonical form", v)
	}
}

// appendCanonicalNumber writes n as RFC 8785 section 3.2.2.3 requires: the
// ECMAScript form of the nearest binary64 value. That is plain decimal
// notation from 1e-6 up to 1e21 and exponent notation outside it, with the
// fewest digits that read back as the same value.
func appendCanonicalNumber(out []byte, n json.Number) ([]byte, error) {
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return nil, fmt.Errorf("%w: %s", errNumberRange, n)
	}
	if f == 0 {
		return append(out, '0'), nil
	}
	if abs := math.Abs(f); abs >= 1e-6 && abs < 1e21 {
		return strconv.AppendFloat(out, f, 'f', -1, 64), nil
	}
	// strconv writes at least two exponent digits ("1e-07"). ECMAScript
	// writes the digits the exponent needs ("1e-7").
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	out = append(out, mantissa...)
	out = append(out, 'e', exponent[0])
	return append(out, strings.TrimLeft(exponent[1:], "0")...), nil
}

// lessUTF16 orders member names by their UTF-16 code units, the order RFC 8785
// section 3.2.3 requires. It differs from byte order for characters outside
// the Basic Multilingual Plane.
func lessUTF16(a, b string) bool {
	ua, ub := utf16.Encode([]rune(a)), utf16.Encode([]rune(b))
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}
