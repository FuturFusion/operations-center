// Command normalize-svg-font stores the tables of the WOFF fonts embedded in
// SVG files without compression.
//
// d2 compresses the embedded font with compress/zlib. Its output changes
// between Go versions, so a generated SVG changes with the Go version, even if
// the graph is the same. Without compression, the font bytes only depend on
// the font and the characters in the graph.
package main

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"regexp"
)

const (
	woffHeaderSize   = 44
	woffTableDirSize = 20
)

var woffDataURL = regexp.MustCompile(`data:application/font-woff;base64,([A-Za-z0-9+/=]+)`)

func main() {
	err := run(".", os.Args[1:])
	if err != nil {
		fmt.Fprintf(os.Stderr, "normalize-svg-font: %v\n", err)
		os.Exit(1)
	}
}

func run(dir string, files []string) error {
	if len(files) == 0 {
		return fmt.Errorf("Usage: normalize-svg-font <file>...")
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}

	defer root.Close()

	for _, file := range files {
		content, err := root.ReadFile(file)
		if err != nil {
			return err
		}

		normalized, err := normalizeSVG(content)
		if err != nil {
			return fmt.Errorf("Failed to normalize %q: %w", file, err)
		}

		if bytes.Equal(content, normalized) {
			continue
		}

		err = root.WriteFile(file, normalized, 0o644)
		if err != nil {
			return err
		}
	}

	return nil
}

func normalizeSVG(svg []byte) ([]byte, error) {
	var replaceErr error

	fonts := 0
	result := woffDataURL.ReplaceAllFunc(svg, func(match []byte) []byte {
		fonts++
		encoded := woffDataURL.FindSubmatch(match)[1]

		font, err := base64.StdEncoding.DecodeString(string(encoded))
		if err != nil {
			replaceErr = fmt.Errorf("Invalid base64 font data: %w", err)
			return match
		}

		font, err = uncompressWOFF(font)
		if err != nil {
			replaceErr = err
			return match
		}

		return []byte("data:application/font-woff;base64," + base64.StdEncoding.EncodeToString(font))
	})
	if replaceErr != nil {
		return nil, replaceErr
	}

	if fonts == 0 {
		return nil, fmt.Errorf("No embedded WOFF font found")
	}

	return result, nil
}

type woffTable struct {
	tag          [4]byte
	origChecksum uint32
	data         []byte
}

// uncompressWOFF rebuilds a WOFF 1.0 font with all tables stored uncompressed.
func uncompressWOFF(font []byte) ([]byte, error) {
	if len(font) < woffHeaderSize || string(font[0:4]) != "wOFF" {
		return nil, fmt.Errorf("Font is not a WOFF font")
	}

	numTables := int(binary.BigEndian.Uint16(font[12:14]))
	metaLength := binary.BigEndian.Uint32(font[28:32])
	privLength := binary.BigEndian.Uint32(font[40:44])
	if metaLength != 0 || privLength != 0 {
		return nil, fmt.Errorf("WOFF fonts with metadata or private data are not supported")
	}

	if len(font) < woffHeaderSize+numTables*woffTableDirSize {
		return nil, fmt.Errorf("WOFF table directory is truncated")
	}

	tables := make([]woffTable, 0, numTables)
	for i := range numTables {
		entry := font[woffHeaderSize+i*woffTableDirSize:]
		offset := binary.BigEndian.Uint32(entry[4:8])
		compLength := binary.BigEndian.Uint32(entry[8:12])
		origLength := binary.BigEndian.Uint32(entry[12:16])

		if uint64(offset)+uint64(compLength) > uint64(len(font)) {
			return nil, fmt.Errorf("WOFF table %q is truncated", entry[0:4])
		}

		if compLength > origLength {
			return nil, fmt.Errorf("WOFF table %q is longer compressed (%d) than uncompressed (%d)", entry[0:4], compLength, origLength)
		}

		data := font[offset : offset+compLength]
		if compLength < origLength {
			var err error
			data, err = inflate(data, origLength)
			if err != nil {
				return nil, fmt.Errorf("Failed to decompress WOFF table %q: %w", entry[0:4], err)
			}
		}

		tables = append(tables, woffTable{
			tag:          [4]byte(entry[0:4]),
			origChecksum: binary.BigEndian.Uint32(entry[16:20]),
			data:         data,
		})
	}

	return buildWOFF(font[0:woffHeaderSize], tables), nil
}

func inflate(data []byte, origLength uint32) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	defer r.Close()

	out, err := io.ReadAll(io.LimitReader(r, int64(origLength)+1))
	if err != nil {
		return nil, err
	}

	if len(out) != int(origLength) {
		return nil, fmt.Errorf("Got %d bytes, want %d", len(out), origLength)
	}

	return out, nil
}

func buildWOFF(header []byte, tables []woffTable) []byte {
	offset := woffHeaderSize + len(tables)*woffTableDirSize

	dir := make([]byte, 0, len(tables)*woffTableDirSize)
	data := make([]byte, 0)
	for _, table := range tables {
		dir = append(dir, table.tag[:]...)
		dir = binary.BigEndian.AppendUint32(dir, uint32(offset+len(data)))
		dir = binary.BigEndian.AppendUint32(dir, uint32(len(table.data)))
		dir = binary.BigEndian.AppendUint32(dir, uint32(len(table.data)))
		dir = binary.BigEndian.AppendUint32(dir, table.origChecksum)

		data = append(data, table.data...)
		for len(data)%4 != 0 {
			data = append(data, 0)
		}
	}

	out := make([]byte, 0, offset+len(data))
	out = append(out, header...)
	out = append(out, dir...)
	out = append(out, data...)
	binary.BigEndian.PutUint32(out[8:12], uint32(len(out)))

	return out
}
