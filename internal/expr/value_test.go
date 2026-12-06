package expr

import (
	"math"
	"testing"
)

func TestToStringOfNumbers(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0, "0"},
		{1, "1"},
		{-9.2, "-9.2"},
		{3.14, "3.14"},
		{0.1 + 0.2, "0.3"},
		{255, "255"},
		{1e21, "1E+21"},
		{0.00001, "1E-05"},
		{123456789012345678, "1.23456789012346E+17"},
		{math.NaN(), "NaN"},
		{math.Inf(1), "Infinity"},
		{math.Inf(-1), "-Infinity"},
	}
	for _, c := range cases {
		if got := ToString(c.in); got != c.want {
			t.Errorf("ToString(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestToStringOfOtherKinds(t *testing.T) {
	cases := []struct {
		in   Value
		want string
	}{
		{nil, ""},
		{true, "true"},
		{false, "false"},
		{"text", "text"},
		{NewArray(1.0), "Array"},
		{NewObject(), "Object"},
	}
	for _, c := range cases {
		if got := ToString(c.in); got != c.want {
			t.Errorf("ToString(%#v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestToNumber(t *testing.T) {
	cases := []struct {
		in   Value
		want float64
	}{
		{nil, 0},
		{true, 1},
		{false, 0},
		{2.5, 2.5},
		{"", 0},
		{"   ", 0},
		{" 12 ", 12},
		{"+3", 3},
		{"-2.99e-2", -0.0299},
		{".5", 0.5},
		{"5.", 5},
		{"0xff", 255},
		{"0xFF", 255},
		{"0o17", 15},
		{"Infinity", math.Inf(1)},
		{"-Infinity", math.Inf(-1)},
	}
	for _, c := range cases {
		if got := ToNumber(c.in); got != c.want {
			t.Errorf("ToNumber(%#v) = %v, want %v", c.in, got, c.want)
		}
	}
	for _, in := range []Value{"abc", "1 2", "inf", "nan", "1_000", "0x", "0xZZ", "infinity", NewArray(), NewObject()} {
		if got := ToNumber(in); !math.IsNaN(got) {
			t.Errorf("ToNumber(%#v) = %v, want NaN", in, got)
		}
	}
}

func TestTruthy(t *testing.T) {
	for _, v := range []Value{nil, false, 0.0, math.Copysign(0, -1), math.NaN(), ""} {
		if Truthy(v) {
			t.Errorf("Truthy(%#v) = true, want false", v)
		}
	}
	for _, v := range []Value{true, 1.0, -1.0, "0", "false", " ", NewArray(), NewObject()} {
		if !Truthy(v) {
			t.Errorf("Truthy(%#v) = false, want true", v)
		}
	}
}

func TestObjectKeepsOrderAndIgnoresCase(t *testing.T) {
	o := NewObject()
	o.Set("Zeta", 1.0)
	o.Set("alpha", 2.0)
	o.Set("ZETA", 3.0)

	if got := o.Keys(); len(got) != 2 || got[0] != "Zeta" || got[1] != "alpha" {
		t.Fatalf("Keys() = %v, want [Zeta alpha]", got)
	}
	if v, ok := o.Get("zeta"); !ok || v != 3.0 {
		t.Errorf("Get(zeta) = %v, %v; want 3, true", v, ok)
	}
	if _, ok := o.Get("missing"); ok {
		t.Error("Get(missing) reported a value")
	}
}

func TestParseJSONKeepsKeyOrder(t *testing.T) {
	v, err := ParseJSON(`{"b": 1, "a": [true, null, "x", 1.5], "c": {"z": {}, "y": []}}`)
	if err != nil {
		t.Fatal(err)
	}
	o, ok := v.(*Object)
	if !ok {
		t.Fatalf("got %T, want *Object", v)
	}
	if got := o.Keys(); len(got) != 3 || got[0] != "b" || got[1] != "a" || got[2] != "c" {
		t.Errorf("Keys() = %v, want [b a c]", got)
	}
	a, _ := o.Get("a")
	items := a.(*Array).Items
	if len(items) != 4 || items[0] != true || items[1] != nil || items[2] != "x" || items[3] != 1.5 {
		t.Errorf("a = %#v", items)
	}
}

func TestParseJSONRejectsBadInput(t *testing.T) {
	for _, in := range []string{"", "   ", "{", `{"a":}`, "[1,]", `{"a":1} x`, "1 2", "undefined"} {
		if _, err := ParseJSON(in); err == nil {
			t.Errorf("ParseJSON(%q) gave no error", in)
		}
	}
}

func TestParseJSONScalars(t *testing.T) {
	cases := []struct {
		in   string
		want Value
	}{
		{"null", nil},
		{"true", true},
		{"12", 12.0},
		{`"s"`, "s"},
		{" 1.5e2 ", 150.0},
	}
	for _, c := range cases {
		got, err := ParseJSON(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseJSON(%q) = %#v, %v; want %#v", c.in, got, err, c.want)
		}
	}
}

func TestToJSON(t *testing.T) {
	v, err := ParseJSON(`{"b":1,"a":[true,null,"x\n\"q\"",1.5],"c":{},"d":[],"e":{"f":"é"}}`)
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "b": 1,
  "a": [
    true,
    null,
    "x\n\"q\"",
    1.5
  ],
  "c": {},
  "d": [],
  "e": {
    "f": "é"
  }
}`
	if got := ToJSON(v); got != want {
		t.Errorf("ToJSON:\n%s\nwant:\n%s", got, want)
	}
	for in, want := range map[string]string{"null": "null", "true": "true", `"a\tb"`: `"a\tb"`, "3": "3"} {
		v, _ := ParseJSON(in)
		if got := ToJSON(v); got != want {
			t.Errorf("ToJSON(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestFromGo(t *testing.T) {
	v := FromGo(map[string]any{
		"b": []any{1, int64(2), "x"},
		"a": map[string]string{"k": "v"},
		"n": nil,
	})
	want := `{
  "a": {
    "k": "v"
  },
  "b": [
    1,
    2,
    "x"
  ],
  "n": null
}`
	if got := ToJSON(v); got != want {
		t.Errorf("FromGo:\n%s\nwant:\n%s", got, want)
	}
}
