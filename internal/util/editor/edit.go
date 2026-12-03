package editor

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"

	"go.yaml.in/yaml/v4"

	"github.com/FuturFusion/operations-center/internal/domain"
	"github.com/FuturFusion/operations-center/internal/util/decodestrict"
)

// Option configures Edit and FromReader.
type Option func(*options)

type options struct {
	decodeOpts  []decodestrict.Option
	formatError func(error) string
}

// WithUnknownFieldHints reports an unknown field with a hint. See
// decodestrict.WithUnknownFieldHints.
func WithUnknownFieldHints(hints map[string]string) Option {
	return func(o *options) {
		o.decodeOpts = append(o.decodeOpts, decodestrict.WithUnknownFieldHints(hints))
	}
}

// WithErrorFormatter sets the function, which formats an error for the user,
// before Edit opens the editor again.
func WithErrorFormatter(formatError func(error) string) Option {
	return func(o *options) {
		o.formatError = formatError
	}
}

func newOptions(opts []Option) options {
	o := options{
		formatError: formatError,
	}

	for _, opt := range opts {
		opt(&o)
	}

	return o
}

func formatError(err error) string {
	message := "Error: " + err.Error()

	var domainErr *domain.Error
	if errors.As(err, &domainErr) && domainErr.Hint() != "" {
		message += "\nHint: " + domainErr.Hint()
	}

	return message
}

// FromReader decodes the YAML document read from r into T and calls apply with
// it. Fields unknown to T cause an error.
func FromReader[T any](r io.Reader, apply func(T) error, opts ...Option) error {
	content, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	return decodeAndApply(content, apply, newOptions(opts))
}

// Edit opens the editor with help followed by current as YAML. It decodes the
// result into T and calls apply with it. Fields unknown to T cause an error. If
// decoding or apply fails, Edit reports the error and opens the editor again.
// Edit does not open the editor again for domain.ErrPreconditionFailed, since
// the change has to be based on the current state.
func Edit[T any](help string, current any, apply func(T) error, opts ...Option) error {
	return edit(terminal{
		spawn:  func(content []byte) ([]byte, error) { return Spawn("", content) },
		stdin:  os.Stdin,
		stdout: os.Stdout,
		stderr: os.Stderr,
	}, help, current, apply, opts...)
}

type terminal struct {
	spawn  func(content []byte) ([]byte, error)
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func edit[T any](term terminal, help string, current any, apply func(T) error, opts ...Option) error {
	o := newOptions(opts)

	b := &bytes.Buffer{}
	b.WriteString(help + "\n\n")

	encoder := yaml.NewEncoder(b)
	encoder.SetIndent(2)

	err := encoder.Encode(current)
	if err != nil {
		return err
	}

	err = encoder.Close()
	if err != nil {
		return err
	}

	content, err := term.spawn(b.Bytes())
	if err != nil {
		return err
	}

	for {
		err = decodeAndApply(content, apply, o)
		if err == nil {
			return nil
		}

		if errors.Is(err, domain.ErrPreconditionFailed) {
			return err
		}

		_, _ = fmt.Fprintln(term.stderr, o.formatError(err))
		_, _ = fmt.Fprintln(term.stdout, "Press enter to open the editor again or ctrl+c to abort change")

		_, err = term.stdin.Read(make([]byte, 1))
		if err != nil {
			return err
		}

		content, err = term.spawn(content)
		if err != nil {
			return err
		}
	}
}

func decodeAndApply[T any](content []byte, apply func(T) error, o options) error {
	var newdata T
	err := decodestrict.YAML(content, &newdata, o.decodeOpts...)
	if err != nil {
		return err
	}

	return apply(newdata)
}
