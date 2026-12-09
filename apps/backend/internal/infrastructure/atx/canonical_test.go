package atx

import (
	"encoding/json"
	"errors"
	"testing"
)

func canonicalOf(t *testing.T, document string) string {
	t.Helper()
	value, err := strictParse([]byte(document))
	if err != nil {
		t.Fatalf("strictParse(%s): %v", document, err)
	}
	out, err := appendCanonical(nil, value)
	if err != nil {
		t.Fatalf("appendCanonical(%s): %v", document, err)
	}
	return string(out)
}

// The example of RFC 8785 section 3.2.4: literals, numbers and a string with
// each kind of escape.
func TestCanonical_WritesTheRFC8785Example(t *testing.T) {
	document := `{
		"numbers": [333333333.33333329, 1E30, 4.50, 2e-3, 0.000000000000000000000000001],
		"string": "\u20ac$\u000F\u000aA'\u0042\u0022\u005c\\\"\/",
		"literals": [null, true, false]
	}`
	want := `{"literals":[null,true,false],"numbers":[333333333.3333333,1e+30,4.5,0.002,1e-27],` +
		`"string":"` + "\u20ac" + `$\u000f\nA'B\"\\\\\"/"}`
	if got := canonicalOf(t, document); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// RFC 8785 section 3.2.3: members are ordered by the UTF-16 code units of
// their names, which is not byte order beyond the Basic Multilingual Plane.
func TestCanonical_OrdersMembersByUTF16CodeUnits(t *testing.T) {
	document := `{"\u20ac":"Euro Sign","\r":"Carriage Return","\ufb33":"Hebrew Letter Dalet With Dagesh",` +
		`"1":"One","\ud83d\ude00":"Emoji: Grinning Face","\u0080":"Control","\u00f6":"Latin Small Letter O With Diaeresis"}`
	want := "{\"\\r\":\"Carriage Return\",\"1\":\"One\",\"\u0080\":\"Control\"," +
		"\"\u00f6\":\"Latin Small Letter O With Diaeresis\",\"\u20ac\":\"Euro Sign\"," +
		"\"\U0001F600\":\"Emoji: Grinning Face\",\"\ufb33\":\"Hebrew Letter Dalet With Dagesh\"}"
	if got := canonicalOf(t, document); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// RFC 8785 section 3.2.2.3 and its appendix B: a number is written in the
// ECMAScript form of its binary64 value.
func TestCanonical_WritesNumbersInTheirECMAScriptForm(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"0", "0"},
		{"-0", "0"},
		{"0.0", "0"},
		{"-0.0", "0"},
		{"1", "1"},
		{"-1", "-1"},
		{"4", "4"},
		{"4.0", "4"},
		{"4.50", "4.5"},
		{"87.5", "87.5"},
		{"1e2", "100"},
		{"2e-3", "0.002"},
		{"0.000001", "0.000001"},
		{"0.0000001", "1e-7"},
		{"1e-7", "1e-7"},
		{"0.000000000000000000000000001", "1e-27"},
		{"1e20", "100000000000000000000"},
		{"123456789012345680000", "123456789012345680000"},
		{"1e21", "1e+21"},
		{"1E30", "1e+30"},
		{"1e23", "1e+23"},
		{"9.999999999999997e22", "9.999999999999997e+22"},
		{"333333333.33333329", "333333333.3333333"},
		{"9007199254740992", "9007199254740992"},
		{"9007199254740993", "9007199254740992"},
		{"295147905179352830000", "295147905179352830000"},
		{"5e-324", "5e-324"},
		{"1.7976931348623157e308", "1.7976931348623157e+308"},
		{"-1.5e-10", "-1.5e-10"},
		{"0.1", "0.1"},
		{"1.0e+2", "100"},
	} {
		out, err := appendCanonicalNumber(nil, json.Number(tc.in))
		if err != nil {
			t.Errorf("%s: %v", tc.in, err)
			continue
		}
		if string(out) != tc.want {
			t.Errorf("%s: got %s, want %s", tc.in, out, tc.want)
		}
	}
}

func TestCanonical_RefusesANumberBeyondBinary64(t *testing.T) {
	for _, in := range []string{"1e309", "-1e309", "1e999"} {
		if _, err := appendCanonicalNumber(nil, json.Number(in)); !errors.Is(err, errNumberRange) {
			t.Errorf("%s: got %v, want errNumberRange", in, err)
		}
	}
}

func TestCanonical_WritesNestedValuesWithoutWhiteSpace(t *testing.T) {
	document := " { \"b\" : [ 1 , { \"z\" : null , \"a\" : [ ] } , \"x\" ] ,\n\t\"a\" : { } , \"c\" : false } "
	want := `{"a":{},"b":[1,{"a":[],"z":null},"x"],"c":false}`
	if got := canonicalOf(t, document); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestCanonical_RefusesAValueWithoutACanonicalForm(t *testing.T) {
	if _, err := appendCanonical(nil, map[string]any{"a": 1.5}); err == nil {
		t.Error("a float64 was written: only the values strictParse returns have a form")
	}
}

func TestStrictParse_RefusesWhatHasNoSingleReading(t *testing.T) {
	deep := ""
	for i := 0; i < maxCredentialDepth+1; i++ {
		deep += "["
	}
	for i := 0; i < maxCredentialDepth+1; i++ {
		deep += "]"
	}
	long := make([]byte, MaxCredentialBytes+1)
	for i := range long {
		long[i] = ' '
	}
	long[0] = '1'
	for name, document := range map[string]string{
		"empty":                  "",
		"white space":            "   ",
		"not JSON":               "{",
		"two values":             `{} {}`,
		"trailing comma":         `{"a":1,}`,
		"missing comma":          `{"a":1 "b":2}`,
		"invalid UTF-8":          "{\"a\":\"\xff\"}",
		"half a surrogate pair":  `{"a":"\ud800"}`,
		"the replacement itself": `{"a":"` + "\ufffd" + `"}`,
		"duplicate":              `{"a":1,"a":2}`,
		"duplicate by case":      `{"trustLevel":4,"TRUSTLEVEL":9}`,
		"duplicate by Kelvin":    `{"k":1,"` + "\u212a" + `":2}`,
		"duplicate by long s":    `{"s":1,"` + "\u017f" + `":2}`,
		"duplicate in depth":     `{"a":[{"b":{"c":1,"C":2}}]}`,
		"too deep":               deep,
		"too long":               string(long),
	} {
		if _, err := strictParse([]byte(document)); !errors.Is(err, ErrParse) {
			t.Errorf("%s: got %v, want ErrParse", name, err)
		}
	}
	// The same name in two objects is not a duplicate.
	if _, err := strictParse([]byte(`{"a":{"x":1},"b":{"x":2,"X2":3}}`)); err != nil {
		t.Errorf("the same name in two objects was refused: %v", err)
	}
}
