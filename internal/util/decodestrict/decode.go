// Package decodestrict provides strict decoding helpers for JSON and YAML
// documents. In contrast to the plain encoding/json and yaml decoders, fields
// present in the document but unknown to the target type are reported as an
// error instead of being silently ignored.
package decodestrict

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/domain"
)

// Option configures the decoding.
type Option func(*options)

type options struct {
	unknownFieldHints map[string]string
}

// WithUnknownFieldHints reports an unknown field with a hint as domain.Error.
// The key of hints is the field name, the value is the hint. Use it to tell the
// user why a known name is not accepted.
func WithUnknownFieldHints(hints map[string]string) Option {
	return func(o *options) {
		o.unknownFieldHints = hints
	}
}

// JSON decodes the JSON document read from r into target. Fields present in the
// document, which are not known to target, cause an error.
func JSON(r io.Reader, target any, opts ...Option) error {
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()

	err := decoder.Decode(target)
	if err != nil {
		return withHint(fmt.Errorf("Failed to decode JSON: %w", err), `unknown field "%s"`, opts)
	}

	return nil
}

// YAML decodes the YAML document in data into target. Fields present in the
// document, which are not known to target, cause an error. An empty document
// leaves target untouched and does not cause an error.
func YAML(data []byte, target any, opts ...Option) error {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	err := decoder.Decode(target)
	if err != nil {
		// An empty document is reported as io.EOF by the decoder, while
		// yaml.Unmarshal accepts it. Keep the more forgiving behavior.
		if errors.Is(err, io.EOF) {
			return nil
		}

		return withHint(fmt.Errorf("Failed to decode YAML: %w", err), "field %s not found in type", opts)
	}

	return nil
}

// withHint returns a domain.Error, if err reports unknown fields, which have a
// hint. The decoders report unknown fields only as text, so match the message
// with unknownFieldFormat. The fields and the hints follow the order of the
// message.
func withHint(err error, unknownFieldFormat string, opts []Option) error {
	o := options{}
	for _, opt := range opts {
		opt(&o)
	}

	type match struct {
		pos  int
		name string
		hint string
	}

	msg := err.Error()
	matches := make([]match, 0, len(o.unknownFieldHints))
	for name, hint := range o.unknownFieldHints {
		pos := strings.Index(msg, fmt.Sprintf(unknownFieldFormat, name))
		if pos >= 0 {
			matches = append(matches, match{pos: pos, name: name, hint: hint})
		}
	}

	if len(matches) == 0 {
		return err
	}

	slices.SortFunc(matches, func(a, b match) int {
		return cmp.Compare(a.pos, b.pos)
	})

	names := make([]string, 0, len(matches))
	hints := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, strconv.Quote(m.name))
		hints = append(hints, m.hint)
	}

	if len(names) == 1 {
		return domain.NewErrorf(domain.ErrInvalidArgument, "", "Field %s is not accepted", names[0]).
			WithHintf("%s", strings.Join(hints, " ")).
			WithCause(err)
	}

	return domain.NewErrorf(domain.ErrInvalidArgument, "", "Fields %s are not accepted", strings.Join(names, ", ")).
		WithHintf("%s", strings.Join(hints, " ")).
		WithCause(err)
}
