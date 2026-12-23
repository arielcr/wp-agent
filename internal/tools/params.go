package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"strings"

	"github.com/arielcr/wp-agent/internal/domain"
)

// DecodeParams decodes a tool's parameters into T. Unknown fields at any
// depth, wrong types and trailing data are invalid_params errors with a message
// the model can act on. So is a key that doesn't match a field's JSON name
// exactly, in the same case, or that appears twice in one object: what a tool
// checks must be what the model sent, as the question and the report show it.
// Missing or null parameters decode as an empty object, so a tool with only
// optional parameters can be called without any.
func DecodeParams[T any](raw json.RawMessage) (T, error) {
	var p T
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		raw = json.RawMessage("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		var zero T
		return zero, invalidParams("%s", describeDecodeError(err))
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		var zero T
		return zero, invalidParams("the parameters must be one JSON object with nothing after it")
	}
	if err := checkKeys(json.NewDecoder(bytes.NewReader(raw)), reflect.TypeFor[T]()); err != nil {
		var zero T
		return zero, err
	}
	return p, nil
}

// checkKeys reads the next value of dec, which encoding/json decoded into t
// already, and returns an invalid_params error for the first key that appears
// twice in one object, or that is not a field's JSON name exactly.
// encoding/json matches names in any case and keeps the last of two keys. In a
// map or an untyped value only duplicates count. t is nil when nothing is
// known of the value.
func checkKeys(dec *json.Decoder, t reflect.Type) error {
	tok, err := dec.Token()
	if err != nil {
		// The value decoded, so this can't happen: the decoder said why.
		return nil
	}
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch tok {
	case json.Delim('{'):
		var fields map[string]reflect.Type
		var elem reflect.Type
		if t != nil && t.Kind() == reflect.Struct {
			fields = jsonFields(t)
		} else if t != nil && t.Kind() == reflect.Map {
			elem = t.Elem()
		}
		seen := map[string]bool{}
		for dec.More() {
			keyTok, err := dec.Token()
			if err != nil {
				return nil
			}
			key, _ := keyTok.(string)
			if seen[key] {
				return invalidParams("parameter %q appears more than once", key)
			}
			seen[key] = true
			next := elem
			if fields != nil {
				ft, ok := fields[key]
				if !ok {
					return unknownKey(key, fields)
				}
				next = ft
			}
			if err := checkKeys(dec, next); err != nil {
				return err
			}
		}
		_, _ = dec.Token()
	case json.Delim('['):
		var elem reflect.Type
		if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
			elem = t.Elem()
		}
		for dec.More() {
			if err := checkKeys(dec, elem); err != nil {
				return err
			}
		}
		_, _ = dec.Token()
	}
	return nil
}

// jsonFields maps the JSON names of the fields of struct t, as encoding/json
// names them, to their types. The fields of an untagged embedded struct are
// its own.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for f := range t.Fields() {
		tag := f.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		switch {
		case tag == "-":
			continue
		case f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct:
			maps.Copy(fields, jsonFields(f.Type))
			continue
		case !f.IsExported():
			continue
		case name == "":
			name = f.Name
		}
		fields[name] = f.Type
	}
	return fields
}

// unknownKey is the error of a key that no field has, which names the field
// when only the case differs.
func unknownKey(key string, fields map[string]reflect.Type) error {
	for name := range fields {
		if strings.EqualFold(name, key) {
			return invalidParams("unknown parameter %q: parameter names match exactly, and this one is %q", key, name)
		}
	}
	return invalidParams("unknown parameter %q", key)
}

func invalidParams(format string, args ...any) *domain.ToolError {
	return &domain.ToolError{Kind: domain.KindInvalidParams, Message: fmt.Sprintf(format, args...)}
}

func describeDecodeError(err error) string {
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &typeErr) && typeErr.Field != "":
		return fmt.Sprintf("parameter %q must be of type %s, not %s", typeErr.Field, typeErr.Type, typeErr.Value)
	case errors.As(err, &typeErr):
		return "the parameters must be a JSON object"
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return "unknown parameter " + strings.TrimPrefix(err.Error(), "json: unknown field ")
	}
	return "the parameters are not valid JSON: " + err.Error()
}

// emptySchema returns the schema of a tool that takes no parameters. Together
// with DecodeParams[struct{}] it makes any parameter an invalid_params error.
func emptySchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)
}

// noParams checks that a tool without parameters got none.
func noParams(raw json.RawMessage) error {
	_, err := DecodeParams[struct{}](raw)
	return err
}
