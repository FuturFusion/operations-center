package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// CompactJSON returns v as JSON in a single line with the values of secret
// keys replaced. Unlike [JSON], it keeps the order of the struct fields.
func CompactJSON(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	c := compactor{decoder: decoder}

	err = c.value()
	if err != nil {
		return nil, err
	}

	return c.buf.Bytes(), nil
}

type compactor struct {
	decoder *json.Decoder
	buf     bytes.Buffer
}

// value copies the next value.
func (c *compactor) value() error {
	token, err := c.decoder.Token()
	if err != nil {
		return err
	}

	switch token {
	case json.Delim('{'):
		return c.items('{', '}', c.member)

	case json.Delim('['):
		return c.items('[', ']', c.value)
	}

	return c.write(Value(token))
}

// items copies the items of an object or an array.
func (c *compactor) items(start byte, end byte, item func() error) error {
	c.buf.WriteByte(start)

	for first := true; c.decoder.More(); first = false {
		if !first {
			c.buf.WriteByte(',')
		}

		err := item()
		if err != nil {
			return err
		}
	}

	c.buf.WriteByte(end)

	_, err := c.decoder.Token()

	return err
}

// member copies the next key and value of an object.
func (c *compactor) member() error {
	token, err := c.decoder.Token()
	if err != nil {
		return err
	}

	key, ok := token.(string)
	if !ok {
		return fmt.Errorf("Unexpected JSON key %v", token)
	}

	err = c.write(key)
	if err != nil {
		return err
	}

	c.buf.WriteByte(':')

	if !IsSecretKey(key) {
		return c.value()
	}

	var value any
	err = c.decoder.Decode(&value)
	if err != nil {
		return err
	}

	if isSecretValue(value) {
		value = Placeholder
	}

	return c.write(value)
}

func (c *compactor) write(v any) error {
	encoder := json.NewEncoder(&c.buf)
	encoder.SetEscapeHTML(false)

	err := encoder.Encode(v)
	if err != nil {
		return err
	}

	// Encode appends a newline.
	c.buf.Truncate(c.buf.Len() - 1)

	return nil
}
