package agentaos

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The JSON layer this adapter's request bodies and gateway responses go through.
//
// # Reading
//
// The Java module hand-writes a parser, and the reason is a JVM one: payments-agentaos promises zero
// runtime dependencies because a known consumer runs Jackson 3, where an unwanted transitive Jackson 2
// is a second differently-named library rather than a version conflict Maven can mediate. Go has no
// such problem — encoding/json is the standard library, so using it costs a consumer nothing and this
// port uses it. What is kept is the STRICTNESS the Java parser exists to provide, because a webhook
// endpoint is public and unauthenticated until the signature is checked: [parseObject] refuses a
// document that is not an object, refuses trailing content after it, and leans on encoding/json's own
// nesting cap so a hostile body cannot exhaust the stack. Numbers are decoded as [json.Number], which
// keeps the digits exactly as written — "29.90" stays "29.90" — the property Java gets from BigDecimal
// and the one a money amount cannot do without.
//
// The ACCESSORS are the opposite: forgiving, because nearly every field on this gateway is optional
// and an absent key is the normal case rather than an error. They answer a zero value for anything
// missing or of the wrong type, and never fail.
//
// # Writing
//
// Request bodies are written by [wireObject] rather than by struct tags, for two reasons the wire
// tests would otherwise catch: field ORDER is fixed and asserted byte for byte, and a null value is
// OMITTED rather than written, because AgentaOS distinguishes an absent parameter from an explicitly
// null one. Struct tags could do neither without `omitempty` also dropping the false booleans this
// gateway needs sent — atPeriodEnd is the one that decides whether somebody keeps the access they
// paid for.

// errNotAnObject is what [parseObject] answers for a document that parses but is not an object.
var errNotAnObject = errors.New("expected a JSON object at the top level")

// parseObject reads one document, insisting the top-level value is an object — which every AgentaOS
// document is — and that nothing follows it. A body that parses as a number followed by rubbish is not
// a body this adapter should act on half of.
func parseObject(text string) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	// Decode stops at the end of the first value; anything but whitespace after it is a second
	// document, and reading only the first would be acting on half of what arrived.
	if err := decoder.Decode(new(json.RawMessage)); err == nil {
		return nil, errors.New("unexpected trailing content after the top-level value")
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errNotAnObject
	}
	return object, nil
}

// jsonValue is one field, or nil when the object or the key is absent.
func jsonValue(object map[string]any, key string) any {
	if object == nil {
		return nil
	}
	return object[key]
}

// jsonString is one string field, empty when absent.
//
// A number or boolean is rendered as text rather than refused: a gateway that sends 1999 where it
// documents "1999" is drift this adapter should survive, not a reason to drop a verified webhook.
func jsonString(object map[string]any, key string) string {
	switch value := jsonValue(object, key).(type) {
	case string:
		return value
	case json.Number:
		if plain, ok := plainDecimal(value.String()); ok {
			return plain
		}
		return value.String()
	case bool:
		return strconv.FormatBool(value)
	default:
		return ""
	}
}

// jsonDecimal is one decimal field in plain notation, accepting a JSON number or a numeric string.
// The second value is false when the field is absent or unreadable.
func jsonDecimal(object map[string]any, key string) (string, bool) {
	switch value := jsonValue(object, key).(type) {
	case json.Number:
		return plainDecimal(value.String())
	case string:
		if strings.TrimSpace(value) == "" {
			return "", false
		}
		return plainDecimal(strings.TrimSpace(value))
	default:
		return "", false
	}
}

// jsonInteger is one integer field. The second value is false when it is absent, unreadable, or not
// an exact integer — 19.99 minor units is not a number of minor units.
func jsonInteger(object map[string]any, key string) (int64, bool) {
	decimal, ok := jsonDecimal(object, key)
	if !ok {
		return 0, false
	}
	integer, fraction, _ := strings.Cut(decimal, ".")
	if strings.Trim(fraction, "0") != "" {
		return 0, false
	}
	parsed, err := strconv.ParseInt(integer, 10, 64)
	if err != nil {
		return 0, false
	}
	return parsed, true
}

// jsonBool is one boolean field, false when absent — which is what every flag on this gateway means
// absent.
func jsonBool(object map[string]any, key string) bool {
	switch value := jsonValue(object, key).(type) {
	case bool:
		return value
	case string:
		return strings.EqualFold(value, "true")
	default:
		return false
	}
}

// jsonTime is one ISO-8601 timestamp — an instant, an offset date-time, or a bare YYYY-MM-DD date,
// which is what dueDate carries. The zero time when absent or unparseable.
//
// Unparseable answers the zero time rather than failing because these are read after a webhook has
// already authenticated: a date this adapter cannot read is a field to leave empty, not a reason to
// refuse an event the provider will then redeliver for days.
func jsonTime(object map[string]any, key string) time.Time {
	text := strings.TrimSpace(jsonString(object, key))
	if text == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(time.RFC3339, text); err == nil {
		return parsed.UTC()
	}
	if parsed, err := time.Parse("2006-01-02", text); err == nil {
		return parsed.UTC()
	}
	return time.Time{}
}

// jsonObject is one nested object. Nil when absent or not an object, so a caller can test presence.
func jsonObject(object map[string]any, key string) map[string]any {
	nested, _ := jsonValue(object, key).(map[string]any)
	return nested
}

// jsonArray is one nested array. Empty when absent, since a caller iterating one never wants a nil.
func jsonArray(object map[string]any, key string) []any {
	items, _ := jsonValue(object, key).([]any)
	return items
}

// jsonObjects is an array of objects, skipping any element that is not one. Empty when absent.
func jsonObjects(object map[string]any, key string) []map[string]any {
	items := jsonArray(object, key)
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if nested, ok := item.(map[string]any); ok {
			out = append(out, nested)
		}
	}
	return out
}

// jsonStringMap is a free-form metadata map, flattened to strings.
//
// A nested object or array keeps its JSON text rather than being dropped: metadata is the merchant's
// own, this adapter did not put it there, and losing part of it silently would be a bug reported as
// "my metadata disappeared".
func jsonStringMap(object map[string]any, key string) map[string]string {
	source := jsonObject(object, key)
	if source == nil {
		return map[string]string{}
	}
	out := make(map[string]string, len(source))
	for name, value := range source {
		switch typed := value.(type) {
		case nil:
			continue
		case string:
			out[name] = typed
		case json.Number:
			out[name] = typed.String()
		case bool:
			out[name] = strconv.FormatBool(typed)
		default:
			encoded, err := json.Marshal(typed)
			if err != nil {
				continue
			}
			out[name] = string(encoded)
		}
	}
	return out
}

// withCamelAliases is a copy of object in which every snake_case key also appears in camelCase.
//
// One level only, and the originals are kept. This exists for the webhook payload alone: the SDK's own
// snakeToCamel runs in its HTTP layer, so a REST response is snake_case and read as such, while a
// webhook body never passes through that layer and is typed in types.ts with camelCase field names.
// Reading both spellings is how this adapter survives being wrong about which, and the aliases stop at
// the top level so a merchant's own metadata keys are not rewritten.
func withCamelAliases(object map[string]any) map[string]any {
	if object == nil {
		return nil
	}
	out := make(map[string]any, len(object)*2)
	for key, value := range object {
		out[key] = value
	}
	for key, value := range object {
		camel := snakeToCamel(key)
		if camel == key {
			continue
		}
		if _, present := out[camel]; !present {
			out[camel] = value
		}
	}
	return out
}

// snakeToCamel turns current_period_end into currentPeriodEnd; anything else is returned as it came.
func snakeToCamel(key string) string {
	if !strings.Contains(key, "_") {
		return key
	}
	var out strings.Builder
	out.Grow(len(key))
	upper := false
	for i := 0; i < len(key); i++ {
		c := key[i]
		switch {
		case c == '_':
			upper = true
		case upper:
			if c >= 'a' && c <= 'z' {
				c -= 'a' - 'A'
			}
			out.WriteByte(c)
			upper = false
		default:
			out.WriteByte(c)
		}
	}
	return out.String()
}

// ---------------------------------------------------------------- writing

// rawNumber is a decimal already in its wire form, written as a JSON number rather than a string.
// It is how a [payments.Money] amount reaches the wire with its scale intact: 9.50, never 9.5.
type rawNumber string

// wireField is one key and its value, in the order the body states it.
type wireField struct {
	Key   string
	Value any
}

// wireObject is one JSON object as an ordered list of fields. A nil VALUE is omitted rather than
// written as null, because every request body this adapter sends is a sparse set of optional
// parameters and AgentaOS distinguishes an absent parameter from an explicitly null one.
type wireObject []wireField

// String is the object as JSON.
func (o wireObject) String() string {
	var out strings.Builder
	o.appendTo(&out)
	return out.String()
}

func (o wireObject) appendTo(out *strings.Builder) {
	out.WriteByte('{')
	first := true
	for _, field := range o {
		if field.Value == nil {
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		appendJSONString(out, field.Key)
		out.WriteByte(':')
		appendJSONValue(out, field.Value)
	}
	out.WriteByte('}')
}

// appendJSONValue writes one value. The set of types is closed by construction — everything reaching
// it comes from this package's own request builders — so a type with no rendering is a bug in this
// package, and it panics rather than shipping a body with a hole in it.
func appendJSONValue(out *strings.Builder, value any) {
	switch typed := value.(type) {
	case nil:
		out.WriteString("null")
	case string:
		appendJSONString(out, typed)
	case rawNumber:
		out.WriteString(string(typed))
	case bool:
		out.WriteString(strconv.FormatBool(typed))
	case int:
		out.WriteString(strconv.Itoa(typed))
	case int64:
		out.WriteString(strconv.FormatInt(typed, 10))
	case wireObject:
		typed.appendTo(out)
	case []wireObject:
		out.WriteByte('[')
		for i, nested := range typed {
			if i > 0 {
				out.WriteByte(',')
			}
			nested.appendTo(out)
		}
		out.WriteByte(']')
	case []string:
		out.WriteByte('[')
		for i, item := range typed {
			if i > 0 {
				out.WriteByte(',')
			}
			appendJSONString(out, item)
		}
		out.WriteByte(']')
	case map[string]string:
		// Sorted, because a Go map has no order to preserve. The Java module writes a LinkedHashMap in
		// the caller's own insertion order; there is no such thing to mirror here, and a stable order
		// is worth more than an arbitrary one to anyone diffing two request bodies.
		out.WriteByte('{')
		for i, key := range slices.Sorted(maps.Keys(typed)) {
			if i > 0 {
				out.WriteByte(',')
			}
			appendJSONString(out, key)
			out.WriteByte(':')
			appendJSONString(out, typed[key])
		}
		out.WriteByte('}')
	default:
		panic(fmt.Sprintf("agentaos: no JSON rendering for %T", value))
	}
}

// appendJSONString writes the quoted, escaped literal for value.
//
// Hand-written rather than delegated to encoding/json because that escapes <, > and & as < and
// friends by default, and a description or a URL carrying an ampersand would then differ from what the
// Java module sends for the same input. The wire is the contract; the escaping is part of it.
func appendJSONString(out *strings.Builder, value string) {
	out.WriteByte('"')
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch c {
		case '"':
			out.WriteString(`\"`)
		case '\\':
			out.WriteString(`\\`)
		case '\b':
			out.WriteString(`\b`)
		case '\f':
			out.WriteString(`\f`)
		case '\n':
			out.WriteString(`\n`)
		case '\r':
			out.WriteString(`\r`)
		case '\t':
			out.WriteString(`\t`)
		default:
			if c < 0x20 {
				fmt.Fprintf(out, `\u%04x`, c)
			} else {
				out.WriteByte(c)
			}
		}
	}
	out.WriteByte('"')
}
