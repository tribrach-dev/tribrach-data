package table

import (
	"slices"

	"github.com/tribrach-dev/tribrach-go/wire"
)

// Shape reports whether a JSON value has the type a schema describes. The
// schema is core's export of a Tribrach.Schema.Ty (Ty.toJson), and this is
// Ty.check read back from it: integers are signed 64-bit, string lengths
// count code points, patterns are core's by their regex, objects allow only
// their properties, and oneOf needs exactly one alternative to match.
func Shape(schema map[string]any, v any) bool {
	if c, ok := schema["const"]; ok {
		return v == c
	}
	if e, ok := schema["enum"].([]any); ok {
		s, isStr := v.(string)
		return isStr && slices.Contains(e, any(s))
	}
	if alts, ok := schema["oneOf"].([]any); ok {
		n := 0
		for _, a := range alts {
			if m, ok := a.(map[string]any); ok && Shape(m, v) {
				n++
			}
		}
		return n == 1
	}
	switch schema["type"] {
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "integer":
		n, ok := v.(int64)
		return ok && within(schema, "minimum", "maximum", n) && multiple(schema, n)
	case "string":
		s, ok := v.(string)
		if !ok {
			return false
		}
		if rx, has := schema["pattern"].(string); has {
			p, known := wire.PatternByRegex(rx)
			if !known || !p.Check(s) {
				return false
			}
			if p.Name == "decimal" {
				return decimalWithin(schema, s)
			}
		}
		return within(schema, "minLength", "maxLength", int64(len([]rune(s))))
	case "array":
		xs, ok := v.([]any)
		if !ok || !within(schema, "minItems", "maxItems", int64(len(xs))) {
			return false
		}
		items, _ := schema["items"].(map[string]any)
		for _, x := range xs {
			if !Shape(items, x) {
				return false
			}
		}
		return true
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return false
		}
		props, _ := schema["properties"].(map[string]any)
		for k := range m {
			if _, ok := props[k]; !ok {
				return false
			}
		}
		req, _ := schema["required"].([]any)
		for _, r := range req {
			if _, ok := m[r.(string)]; !ok {
				return false
			}
		}
		for k, x := range m {
			if !Shape(props[k].(map[string]any), x) {
				return false
			}
		}
		return true
	}
	return false
}

func bound(schema map[string]any, key string) (int64, bool) {
	n, ok := schema[key].(int64)
	return n, ok
}

func within(schema map[string]any, lo, hi string, n int64) bool {
	if b, ok := bound(schema, lo); ok && n < b {
		return false
	}
	if b, ok := bound(schema, hi); ok && n > b {
		return false
	}
	return true
}

func multiple(schema map[string]any, n int64) bool {
	m, ok := bound(schema, "multipleOf")
	return !ok || (m != 0 && n%m == 0)
}

// decimalWithin checks a decimal string's bounds, which core puts under
// x-tribrach because JSON Schema can't bound a string's number.
func decimalWithin(schema map[string]any, s string) bool {
	var r wire.Reader
	n := r.Decimal(s, "", wire.IntBounds{})
	if r.Err != nil {
		return false
	}
	x, _ := schema["x-tribrach"].(map[string]any)
	return within(x, "minimum", "maximum", n)
}
