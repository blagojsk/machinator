package agentaos

import (
	"strings"
	"testing"
	"time"
)

// jsontestBody parses the one document most of this file's accessor tests read fields from, matching
// JsonReaderTest's shared Accessors fixture.
func jsontestBody(t *testing.T) map[string]any {
	t.Helper()
	body, err := parseObject(`{
		"text": "hi",
		"number": 19.99,
		"minor": 1999,
		"big": 9223372036854775808,
		"fraction": 1.5,
		"expNumber": 1e3,
		"flag": true,
		"flagText": "TRUE",
		"when": "2026-09-01T00:00:00Z",
		"whenFrac": "2026-09-01T00:00:00.5Z",
		"offset": "2026-09-01T02:00:00+02:00",
		"date": "2026-09-01",
		"broken": "not-a-date",
		"nested": {"a": 1},
		"list": [1, 2],
		"items": [{"id": "a"}, 7, {"id": "b"}],
		"meta": {"s": "v", "n": 7, "b": false, "o": {"deep": 1}, "arr": [1, 2], "nul": null},
		"nothing": null,
		"numericText": " 42 "
	}`)
	if err != nil {
		t.Fatalf("parseObject: %v", err)
	}
	return body
}

// ---------------------------------------------------------------- writing

func TestWireObjectWritesFieldsInTheOrderGiven(t *testing.T) {
	object := wireObject{
		{"linkId", "pl_9d3"},
		{"amount", rawNumber("29.99")},
		{"currency", "EUR"},
	}
	want := `{"linkId":"pl_9d3","amount":29.99,"currency":"EUR"}`
	if got := object.String(); got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}
}

func TestWireObjectOmitsANilValueRatherThanWritingNull(t *testing.T) {
	// AgentaOS distinguishes an absent parameter from an explicitly null one, so a nil field must not
	// reach the wire at all.
	object := wireObject{
		{"a", nil},
		{"b", 1},
		{"c", nil},
	}
	want := `{"b":1}`
	if got := object.String(); got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}
}

func TestWireObjectWithNoFieldsIsAnEmptyObject(t *testing.T) {
	empty := wireObject{}
	if got := empty.String(); got != "{}" {
		t.Errorf("String() = %s, want {}", got)
	}
}

func TestWireObjectWritesNestedObjectsAndArrays(t *testing.T) {
	inner := wireObject{
		{"key", "vat"},
		{"required", true},
	}
	object := wireObject{
		{"checkoutFields", []wireObject{inner}},
		{"networks", []string{"eip155:8453", "eip155:1"}},
	}
	want := `{"checkoutFields":[{"key":"vat","required":true}],"networks":["eip155:8453","eip155:1"]}`
	if got := object.String(); got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}
}

func TestWireObjectWritesAStringMapInSortedKeyOrder(t *testing.T) {
	// A Go map has no order to preserve, unlike the Java module's caller-ordered LinkedHashMap; a stable
	// order is worth more than an arbitrary one to anyone diffing two request bodies.
	object := wireObject{
		{"metadata", map[string]string{"b": "2", "a": "1", "c": "3"}},
	}
	want := `{"metadata":{"a":"1","b":"2","c":"3"}}`
	if got := object.String(); got != want {
		t.Errorf("String() = %s, want %s", got, want)
	}
}

func TestRawNumberReachesTheWireUnquotedWithItsScaleIntact(t *testing.T) {
	object := wireObject{{"amount", rawNumber("9.50")}}
	want := `{"amount":9.50}`
	if got := object.String(); got != want {
		t.Errorf("String() = %s, want %s — the scale must survive", got, want)
	}
}

func TestAppendJSONStringEscapesExactlyWhatRfc8259RequiresAndNothingElse(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{"the two-character escapes and a control character", "a\"b\\c\nd\te\x01f", `a\"b\\c\nd\te\u0001f`},
		{"backspace, form feed and carriage return", "\b\f\r", `\b\f\r`},
		{"a forward slash, left alone", "a/b", "a/b"},
		{
			// Hand-written rather than delegated to encoding/json, which escapes these three by default;
			// a description or URL carrying an ampersand must reach the wire exactly as written.
			name:  "angle brackets and an ampersand, left alone",
			input: "<b>&",
			want:  "<b>&",
		},
		{"non-ASCII passes through literally", "Благој", "Благој"},
		{"an emoji passes through literally", "😀", "😀"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var out strings.Builder
			appendJSONString(&out, test.input)
			want := `"` + test.want + `"`
			if got := out.String(); got != want {
				t.Errorf("appendJSONString(%q) = %s, want %s", test.input, got, want)
			}
		})
	}
}

func TestAppendJSONValuePanicsForATypeWithNoRendering(t *testing.T) {
	// The set of types appendJSONValue accepts is closed by construction: everything reaching it comes
	// from this package's own request builders, so a type with no rendering is a bug in this package
	// and it panics rather than shipping a body with a hole in it.
	defer func() {
		r := recover()
		if r == nil {
			t.Fatal("want a panic, got none")
		}
		if msg, ok := r.(string); !ok || !strings.Contains(msg, "no JSON rendering") {
			t.Errorf("panic value = %v, want it to mention %q", r, "no JSON rendering")
		}
	}()
	_ = wireObject{{"x", struct{}{}}}.String()
}

// ---------------------------------------------------------------- reading: parseObject

func TestParseObjectRefusesATopLevelValueThatIsNotAnObject(t *testing.T) {
	tests := []struct {
		name         string
		input        string
		wantContains string
	}{
		{"an array", "[1,2,3]", "expected a JSON object"},
		{"a bare string", `"a string"`, "expected a JSON object"},
		{"a bare number", "42", "expected a JSON object"},
		{"garbage that is not JSON at all", "not json at all", ""},
		{"trailing content after a top-level object", "{} {}", "trailing content"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body, err := parseObject(test.input)
			if err == nil {
				t.Fatalf("parseObject(%q): want an error, got none", test.input)
			}
			if body != nil {
				t.Errorf("parseObject(%q): body = %v, want nil", test.input, body)
			}
			if test.wantContains != "" && !strings.Contains(err.Error(), test.wantContains) {
				t.Errorf("parseObject(%q): error %q does not contain %q", test.input, err.Error(), test.wantContains)
			}
		})
	}
}

func TestParseObjectAcceptsAnEmptyAndANestedDocument(t *testing.T) {
	empty, err := parseObject("{}")
	if err != nil {
		t.Fatalf("parseObject(\"{}\"): %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("parseObject(\"{}\") = %v, want empty", empty)
	}

	nested, err := parseObject(`{"a":{"b":1}}`)
	if err != nil {
		t.Fatalf("parseObject: %v", err)
	}
	if jsonObject(nested, "a") == nil {
		t.Error("want the nested object to be readable")
	}
}

// ---------------------------------------------------------------- reading: accessors

func TestJsonStringRendersScalarsAsTextAndIsForgivingOfEverythingElse(t *testing.T) {
	body := jsontestBody(t)

	if got := jsonString(body, "text"); got != "hi" {
		t.Errorf("jsonString(text) = %q, want %q", got, "hi")
	}
	if got := jsonString(body, "number"); got != "19.99" {
		t.Errorf("jsonString(number) = %q, want %q", got, "19.99")
	}
	if got := jsonString(body, "flag"); got != "true" {
		t.Errorf("jsonString(flag) = %q, want %q", got, "true")
	}
	if got := jsonString(body, "missing"); got != "" {
		t.Errorf("jsonString(missing) = %q, want empty", got)
	}
	if got := jsonString(nil, "text"); got != "" {
		t.Errorf("jsonString(nil map) = %q, want empty", got)
	}
	if got := jsonString(body, "nested"); got != "" {
		t.Errorf("jsonString(nested) = %q, want empty for a wrong-typed value", got)
	}
}

func TestJsonDecimalAndJsonInteger(t *testing.T) {
	body := jsontestBody(t)

	t.Run("jsonDecimal", func(t *testing.T) {
		decimalTests := []struct {
			key      string
			want     string
			wantOK   bool
			describe string
		}{
			{"number", "19.99", true, "a JSON number"},
			{"numericText", "42", true, "a numeric string is accepted"},
			{"text", "", false, "a non-numeric string"},
			{"nothing", "", false, "a JSON null"},
			{"missing", "", false, "an absent key"},
		}
		for _, test := range decimalTests {
			t.Run(test.describe, func(t *testing.T) {
				got, ok := jsonDecimal(body, test.key)
				if got != test.want || ok != test.wantOK {
					t.Errorf("jsonDecimal(%s) = %q, %v, want %q, %v", test.key, got, ok, test.want, test.wantOK)
				}
			})
		}
	})

	t.Run("jsonInteger", func(t *testing.T) {
		integerTests := []struct {
			key      string
			want     int64
			wantOK   bool
			describe string
		}{
			{"minor", 1999, true, "an exact integer"},
			{"expNumber", 1000, true, "1e3 reads as 1000"},
			{"number", 0, false, "19.99 is not a number of minor units"},
			{"fraction", 0, false, "1.5 is not an exact integer"},
			{"big", 0, false, "an integer that overflows int64"},
			{"missing", 0, false, "an absent key"},
		}
		for _, test := range integerTests {
			t.Run(test.describe, func(t *testing.T) {
				got, ok := jsonInteger(body, test.key)
				if got != test.want || ok != test.wantOK {
					t.Errorf("jsonInteger(%s) = %d, %v, want %d, %v", test.key, got, ok, test.want, test.wantOK)
				}
			})
		}
	})
}

func TestJsonBool(t *testing.T) {
	body := jsontestBody(t)

	tests := []struct {
		key      string
		want     bool
		describe string
	}{
		{"flag", true, "a literal true"},
		{"flagText", true, "the string true"},
		{"missing", false, "an absent key"},
		{"number", false, "a number is not a boolean"},
	}
	for _, test := range tests {
		t.Run(test.describe, func(t *testing.T) {
			if got := jsonBool(body, test.key); got != test.want {
				t.Errorf("jsonBool(%s) = %v, want %v", test.key, got, test.want)
			}
		})
	}
}

func TestJsonTimeReadsEveryTimestampShapeTheGatewayUses(t *testing.T) {
	body := jsontestBody(t)

	tests := []struct {
		key      string
		want     string // RFC 3339, empty for the zero time
		describe string
	}{
		{"when", "2026-09-01T00:00:00Z", "an instant with no fraction"},
		{"whenFrac", "2026-09-01T00:00:00.5Z", "an instant with fractional seconds"},
		{"offset", "2026-09-01T00:00:00Z", "an offset date-time, converted to UTC"},
		{"date", "2026-09-01T00:00:00Z", "a bare date"},
		{"missing", "", "an absent key"},
		{"broken", "", "an unparseable value"},
	}
	for _, test := range tests {
		t.Run(test.describe, func(t *testing.T) {
			got := jsonTime(body, test.key)
			if test.want == "" {
				if !got.IsZero() {
					t.Errorf("jsonTime(%s) = %s, want the zero time", test.key, got)
				}
				return
			}
			want, err := time.Parse(time.RFC3339, test.want)
			if err != nil {
				t.Fatalf("bad expectation %q: %v", test.want, err)
			}
			if !got.Equal(want) {
				t.Errorf("jsonTime(%s) = %s, want %s", test.key, got.Format(time.RFC3339), test.want)
			}
			if got.Location() != time.UTC {
				t.Errorf("jsonTime(%s) location = %v, want UTC", test.key, got.Location())
			}
		})
	}
}

func TestJsonObjectJsonArrayAndJsonObjects(t *testing.T) {
	body := jsontestBody(t)

	if jsonObject(body, "nested") == nil {
		t.Error("jsonObject(nested) = nil, want the nested object")
	}
	if got := jsonObject(body, "missing"); got != nil {
		t.Errorf("jsonObject(missing) = %v, want nil", got)
	}
	if got := jsonObject(body, "text"); got != nil {
		t.Errorf("jsonObject(text) = %v, want nil for a wrong-typed value", got)
	}

	if got := jsonArray(body, "list"); len(got) != 2 {
		t.Errorf("jsonArray(list) has %d elements, want 2", len(got))
	}
	if got := jsonArray(body, "missing"); len(got) != 0 {
		t.Errorf("jsonArray(missing) = %v, want empty", got)
	}

	// A non-object element in the array is skipped rather than failing the whole read.
	items := jsonObjects(body, "items")
	if len(items) != 2 {
		t.Fatalf("jsonObjects(items) has %d elements, want 2", len(items))
	}
	if got := jsonString(items[1], "id"); got != "b" {
		t.Errorf("jsonObjects(items)[1].id = %q, want %q", got, "b")
	}
	if got := jsonObjects(body, "missing"); len(got) != 0 {
		t.Errorf("jsonObjects(missing) = %v, want empty", got)
	}
}

func TestJsonStringMapFlattensMetadataAndKeepsANestedValueAsItsJSON(t *testing.T) {
	body := jsontestBody(t)
	meta := jsonStringMap(body, "meta")

	// Metadata is the merchant's own; losing a nested object or array silently would be a bug reported
	// as "my metadata disappeared".
	tests := []struct{ key, want string }{
		{"s", "v"},
		{"n", "7"},
		{"b", "false"},
		{"o", `{"deep":1}`},
		{"arr", "[1,2]"},
	}
	for _, test := range tests {
		if got := meta[test.key]; got != test.want {
			t.Errorf("meta[%q] = %q, want %q", test.key, got, test.want)
		}
	}
	if _, present := meta["nul"]; present {
		t.Error("a nil value should be skipped, not written as the string \"null\"")
	}

	absent := jsonStringMap(body, "missing")
	if absent == nil {
		t.Error("jsonStringMap(missing) = nil, want an empty non-nil map")
	}
	if len(absent) != 0 {
		t.Errorf("jsonStringMap(missing) = %v, want empty", absent)
	}
}

// ---------------------------------------------------------------- reading: camelCase aliases

func TestWithCamelAliases(t *testing.T) {
	t.Run("adds a camelCase twin without losing the original", func(t *testing.T) {
		body, err := parseObject(`{"current_period_end":"x","id":"y"}`)
		if err != nil {
			t.Fatalf("parseObject: %v", err)
		}
		aliased := withCamelAliases(body)
		if aliased["currentPeriodEnd"] != "x" {
			t.Errorf("currentPeriodEnd = %v, want %q", aliased["currentPeriodEnd"], "x")
		}
		if aliased["current_period_end"] != "x" {
			t.Errorf("current_period_end = %v, want %q", aliased["current_period_end"], "x")
		}
		if aliased["id"] != "y" {
			t.Errorf("id = %v, want %q", aliased["id"], "y")
		}
	})

	t.Run("leaves an already camelCase key alone", func(t *testing.T) {
		aliased := withCamelAliases(map[string]any{"currentPeriodEnd": "x"})
		if len(aliased) != 1 || aliased["currentPeriodEnd"] != "x" {
			t.Errorf("aliased = %v, want only currentPeriodEnd = x", aliased)
		}
	})

	t.Run("does not overwrite a camelCase key that is already there", func(t *testing.T) {
		source := map[string]any{"amountMinor": "camel", "amount_minor": "snake"}
		if got := withCamelAliases(source)["amountMinor"]; got != "camel" {
			t.Errorf("amountMinor = %v, want %q", got, "camel")
		}
	})

	t.Run("does not descend into nested objects", func(t *testing.T) {
		body, err := parseObject(`{"metadata":{"order_ref":"a"}}`)
		if err != nil {
			t.Fatalf("parseObject: %v", err)
		}
		aliased := withCamelAliases(body)
		metadata := jsonObject(aliased, "metadata")
		if len(metadata) != 1 || metadata["order_ref"] != "a" {
			t.Errorf("metadata = %v, want only order_ref untouched", metadata)
		}
	})

	t.Run("passes nil through", func(t *testing.T) {
		if got := withCamelAliases(nil); got != nil {
			t.Errorf("withCamelAliases(nil) = %v, want nil", got)
		}
	})
}

func TestSnakeToCamelConvertsOnlyWhereThereIsAnUnderscore(t *testing.T) {
	tests := []struct{ key, want string }{
		{"plain", "plain"},
		{"x402_url", "x402Url"},
		{"a_b_c", "aBC"},
		{"trailing_", "trailing"},
	}
	for _, test := range tests {
		if got := snakeToCamel(test.key); got != test.want {
			t.Errorf("snakeToCamel(%q) = %q, want %q", test.key, got, test.want)
		}
	}
}
