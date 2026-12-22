package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/arielcr/wp-agent/internal/domain"
)

// DecodeParams decodes a tool's parameters into T. Unknown fields at any
// depth, wrong types and trailing data are invalid_params errors with a message
// the model can act on. Missing or null parameters decode as an empty object,
// so a tool with only optional parameters can be called without any.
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
	return p, nil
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
