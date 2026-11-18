package httpapi

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/zakiego/wa-hub/internal/queries"
)

// The JavaScript coercions app.ts leans on, for request values.

// num is Number(s) for a query or path value; ok is false for NaN.
func num(s string) (float64, bool) { return queries.Num(s) }

// orDefault is `Number(s) || def`: NaN and 0 give def.
func orDefault(s string, present bool, def float64) float64 {
	if !present {
		return def
	}
	if v, ok := num(s); ok && v != 0 {
		return v
	}
	return def
}

// clampInt is Math.min(Math.max(v, lo), hi), floored to an int.
func clampInt(v float64, lo, hi int) int {
	return int(math.Floor(math.Min(math.Max(v, float64(lo)), float64(hi))))
}

// integer reports whether v is a whole number, as Number.isInteger.
func integer(v float64) bool {
	return !math.IsInf(v, 0) && !math.IsNaN(v) && v == math.Trunc(v)
}

// idParam is a path id that must be an integer after Number(): "1.0" is 1.
func idParam(s string) (int64, bool) {
	v, ok := num(s)
	if !ok || !integer(v) {
		return 0, false
	}
	return int64(v), true
}

// optionalID is `Number(s) || null` for before and around. A value that is
// not a whole number can match no message, so it becomes -1, which can't
// either.
func optionalID(s string, present bool) *int64 {
	if !present {
		return nil
	}
	v, ok := num(s)
	if !ok || v == 0 {
		return nil
	}
	id := int64(-1)
	if integer(v) {
		id = int64(v)
	}
	return &id
}

// jsNumberOf is Number(v) for a decoded JSON value; ok is false for NaN.
// missing stands for undefined.
func jsNumberOf(v any, missing bool) (float64, bool) {
	if missing {
		return 0, false
	}
	switch x := v.(type) {
	case nil:
		return 0, true
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		return num(x)
	case []any:
		switch len(x) {
		case 0:
			return 0, true
		case 1:
			return num(jsString(x[0]))
		}
	}
	return 0, false
}

// jsString is String(v) for a decoded JSON value.
func jsString(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return jsNumberText(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			if e != nil {
				parts[i] = jsString(e)
			}
		}
		return strings.Join(parts, ",")
	case map[string]any:
		return "[object Object]"
	}
	return ""
}

// jsNumberText prints a number the way JavaScript does for the values a
// request carries.
func jsNumberText(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	if a := math.Abs(f); a >= 1e21 || a < 1e-6 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		s = strings.Replace(s, "e+0", "e+", 1)
		s = strings.Replace(s, "e-0", "e-", 1)
		return s
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// numArg binds a number: a whole one as int64, else float64.
func numArg(f float64) any {
	if integer(f) && math.Abs(f) < 1<<63 {
		return int64(f)
	}
	return f
}

// marshal is JSON.stringify: no HTML escaping, no trailing newline.
func marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// ordered is a JSON object that keeps its keys in insertion order, as a JS
// object does.
type ordered struct {
	keys []string
	vals map[string]any
}

func (o *ordered) set(k string, v any) {
	if o.vals == nil {
		o.vals = map[string]any{}
	}
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *ordered) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, _ := marshal(k)
		vb, err := marshal(o.vals[k])
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// merge is `{...a, ...extra}` for a struct a: its fields, then extra's.
func merge(a any, extra ...any) (*ordered, error) {
	b, err := marshal(a)
	if err != nil {
		return nil, err
	}
	o := &ordered{}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		o.set(t.(string), raw)
	}
	for i := 0; i+1 < len(extra); i += 2 {
		o.set(extra[i].(string), extra[i+1])
	}
	return o, nil
}
