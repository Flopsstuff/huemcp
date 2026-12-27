package jsv

import (
	"math"
	"testing"
)

// The expected strings are what JSON.stringify and String() give in Node.
func TestStringifyMatchesJavaScript(t *testing.T) {
	v, err := Parse([]byte(`{"b":1,"10":2,"a":{"x":[1,2.5,-0,1e21,1e-7,0.000001,123456789012]},"2":"q\"\\\n\u0001<>&\u2028","01":true,"4294967295":null,"empty":{},"list":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	compact := `{"2":"q\"\\\n\u0001<>&` + "\u2028" + `","10":2,"b":1,"a":{"x":[1,2.5,0,1e+21,1e-7,0.000001,123456789012]},"01":true,"4294967295":null,"empty":{},"list":[]}`
	if got := Stringify(v, ""); got != compact {
		t.Fatalf("got  %s\nwant %s", got, compact)
	}
	indented := "{\n  \"2\": \"q\\\"\\\\\\n\\u0001<>&\u2028\",\n  \"10\": 2,\n  \"b\": 1,\n  \"a\": {\n    \"x\": [\n      1,\n      2.5,\n      0,\n      1e+21,\n      1e-7,\n      0.000001,\n      123456789012\n    ]\n  },\n  \"01\": true,\n  \"4294967295\": null,\n  \"empty\": {},\n  \"list\": []\n}"
	if got := Stringify(v, "  "); got != indented {
		t.Fatalf("got  %s\nwant %s", got, indented)
	}
}

func TestDuplicateKeyKeepsFirstPlaceAndLastValue(t *testing.T) {
	v, _ := Parse([]byte(`{"a":1,"b":2,"a":3}`))
	if got := Stringify(v, ""); got != `{"a":3,"b":2}` {
		t.Fatal(got)
	}
}

func TestParseRejectsWhatJSONParseRejects(t *testing.T) {
	for _, bad := range []string{"", "{x", "[1,]", "1 2", "{'a':1}", "NaN"} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	if v, err := Parse([]byte(" 1e400 ")); err != nil || !math.IsInf(v.(float64), 1) {
		t.Errorf("1e400: %v %v", v, err)
	}
}

// Variables, so that the sum is a float64 sum and not an exact constant.
var pointOne, pointTwo = 0.1, 0.2

func TestStringAndTruthy(t *testing.T) {
	for _, c := range []struct {
		v    any
		want string
	}{
		{nil, "null"}, {Undefined, "undefined"}, {1.0, "1"}, {-0.0, "0"}, {pointOne + pointTwo, "0.30000000000000004"},
		{math.NaN(), "NaN"}, {[]any{1.0, nil, "a"}, "1,,a"}, {NewObject(), "[object Object]"}, {true, "true"},
	} {
		if got := String(c.v); got != c.want {
			t.Errorf("String(%v) = %q, want %q", c.v, got, c.want)
		}
	}
	for _, v := range []any{nil, Undefined, false, 0.0, "", math.NaN()} {
		if Truthy(v) {
			t.Errorf("%v is truthy", v)
		}
	}
	for _, v := range []any{true, 1.0, "0", []any{}, NewObject()} {
		if !Truthy(v) {
			t.Errorf("%v is falsy", v)
		}
	}
}

func TestRoundIsMathRound(t *testing.T) {
	for in, want := range map[float64]float64{2.5: 3, -2.5: -2, 0.49999999999999994: 0, -0.5: 0, 101.6: 102, -38.1: -38} {
		if got := Round(in); got != want {
			t.Errorf("Round(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestEncodeURIComponent(t *testing.T) {
	if got := EncodeURIComponent("../a b/ё!*'()~_-.?&="); got != "..%2Fa%20b%2F%D1%91!*'()~_-.%3F%26%3D" {
		t.Fatal(got)
	}
}

func TestTrimAndUTF16Len(t *testing.T) {
	if got := Trim("\uFEFF\u00a0 x \u2003\n"); got != "x" {
		t.Fatalf("%q", got)
	}
	if got := Trim("\u0085x"); got != "\u0085x" {
		t.Fatalf("NEL is not JavaScript white space: %q", got)
	}
	if UTF16Len("a😀") != 3 {
		t.Fatal("UTF-16 length")
	}
}
