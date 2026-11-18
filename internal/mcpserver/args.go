package mcpserver

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"

	"github.com/zakiego/wa-hub/internal/jsstr"
)

// param is one tool argument: its JSON Schema and the check zod ran on it.
// The schema and the check come from the same values, so they can't drift.
type param struct {
	name, desc string
	kind       string // "string", "integer" or "enum"
	optional   bool
	def        any // a default makes the argument optional
	min, max   *float64
	positive   bool
	enum       []string
}

func f(v float64) *float64 { return &v }

// schema is the tool's input schema: an object with no other properties.
func schema(params []param) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, p := range params {
		s := map[string]any{}
		switch p.kind {
		case "string":
			s["type"] = "string"
			if p.min != nil {
				s["minLength"] = *p.min
			}
			if p.max != nil {
				s["maxLength"] = *p.max
			}
		case "integer":
			s["type"] = "integer"
			if p.positive {
				s["exclusiveMinimum"] = 0
			}
			if p.min != nil {
				s["minimum"] = *p.min
			}
			if p.max != nil {
				s["maximum"] = *p.max
			}
		case "enum":
			s["type"] = "string"
			s["enum"] = p.enum
		}
		if p.def != nil {
			s["default"] = p.def
		}
		if p.desc != "" {
			s["description"] = p.desc
		}
		props[p.name] = s
		if !p.optional && p.def == nil {
			required = append(required, p.name)
		}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
		"$schema":              "http://json-schema.org/draft-07/schema#",
	}
}

// parse checks raw arguments against params and fills in defaults. Strings
// come back as string, integers as int64; an absent optional is missing.
func parse(raw json.RawMessage, params []param) (map[string]any, error) {
	in := map[string]any{}
	if len(raw) > 0 && string(raw) != "null" {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		if err := dec.Decode(&in); err != nil {
			return nil, fmt.Errorf("arguments must be an object")
		}
	}
	var unknown []string
	for k := range in {
		if !slices.ContainsFunc(params, func(p param) bool { return p.name == k }) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, fmt.Errorf("unrecognized keys: %s", strings.Join(unknown, ", "))
	}
	out := map[string]any{}
	for _, p := range params {
		v, ok := in[p.name]
		if !ok || v == nil {
			if p.def != nil {
				out[p.name] = p.def
				continue
			}
			if p.optional {
				continue
			}
			return nil, fmt.Errorf("%s: required", p.name)
		}
		switch p.kind {
		case "string", "enum":
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("%s: expected string", p.name)
			}
			n := float64(jsstr.Len(s))
			if p.min != nil && n < *p.min {
				return nil, fmt.Errorf("%s: too short, at least %v characters", p.name, *p.min)
			}
			if p.max != nil && n > *p.max {
				return nil, fmt.Errorf("%s: too long, at most %v characters", p.name, *p.max)
			}
			if p.kind == "enum" && !slices.Contains(p.enum, s) {
				return nil, fmt.Errorf("%s: expected one of %s", p.name, strings.Join(p.enum, ", "))
			}
			out[p.name] = s
		case "integer":
			num, ok := v.(json.Number)
			if !ok {
				return nil, fmt.Errorf("%s: expected number", p.name)
			}
			x, err := num.Float64()
			if err != nil || x != math.Trunc(x) || math.Abs(x) > 1<<53 {
				return nil, fmt.Errorf("%s: expected integer", p.name)
			}
			if p.positive && x <= 0 {
				return nil, fmt.Errorf("%s: must be positive", p.name)
			}
			if p.min != nil && x < *p.min {
				return nil, fmt.Errorf("%s: must be at least %v", p.name, *p.min)
			}
			if p.max != nil && x > *p.max {
				return nil, fmt.Errorf("%s: must be at most %v", p.name, *p.max)
			}
			out[p.name] = int64(x)
		}
	}
	return out, nil
}

func str(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func integer(m map[string]any, k string) int64 {
	switch v := m[k].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	}
	return 0
}

func optInt(m map[string]any, k string) *int64 {
	if v, ok := m[k].(int64); ok {
		return &v
	}
	return nil
}
