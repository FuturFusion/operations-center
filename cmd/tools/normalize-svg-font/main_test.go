package main

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

type testTable struct {
	tag      string
	data     []byte
	compress bool
}

// newWOFF builds a WOFF 1.0 font. Compressed tables use the given zlib level.
func newWOFF(t *testing.T, level int, tables ...testTable) []byte {
	t.Helper()

	offset := woffHeaderSize + len(tables)*woffTableDirSize
	dir := []byte{}
	data := []byte{}
	for _, table := range tables {
		stored := table.data
		if table.compress {
			var buf bytes.Buffer
			w, err := zlib.NewWriterLevel(&buf, level)
			require.NoError(t, err)
			_, err = w.Write(table.data)
			require.NoError(t, err)
			require.NoError(t, w.Close())
			// WOFF stores a table compressed only if this makes it smaller.
			if buf.Len() < len(table.data) {
				stored = buf.Bytes()
			}
		}

		dir = append(dir, table.tag...)
		dir = binary.BigEndian.AppendUint32(dir, uint32(offset+len(data)))
		dir = binary.BigEndian.AppendUint32(dir, uint32(len(stored)))
		dir = binary.BigEndian.AppendUint32(dir, uint32(len(table.data)))
		dir = binary.BigEndian.AppendUint32(dir, 0x01020304)

		data = append(data, stored...)
		for len(data)%4 != 0 {
			data = append(data, 0)
		}
	}

	header := make([]byte, woffHeaderSize, woffHeaderSize+len(dir)+len(data))
	copy(header, "wOFF")
	binary.BigEndian.PutUint32(header[4:8], 0x00010000)
	binary.BigEndian.PutUint32(header[8:12], uint32(offset+len(data)))
	binary.BigEndian.PutUint16(header[12:14], uint16(len(tables)))
	binary.BigEndian.PutUint32(header[16:20], 1234)
	binary.BigEndian.PutUint16(header[20:22], 1)

	out := append(header, dir...)

	return append(out, data...)
}

func svgWithFont(font []byte) []byte {
	return []byte(`<svg><style>@font-face { src: url("data:application/font-woff;base64,` + base64.StdEncoding.EncodeToString(font) + `"); }</style><text>x</text></svg>`)
}

var (
	cmapData = bytes.Repeat([]byte("a"), 17)
	headData = bytes.Repeat([]byte("head-table-data-"), 20)
	glyfData = []byte("glyf data with odd length")
)

func Test_uncompressWOFF(t *testing.T) {
	tests := []struct {
		name string
		font func(t *testing.T) []byte

		assertErr require.ErrorAssertionFunc
		want      func(t *testing.T) []byte
	}{
		{
			name: "compressed tables are stored uncompressed and padded",
			font: func(t *testing.T) []byte {
				t.Helper()
				return newWOFF(t, zlib.BestCompression,
					testTable{tag: "cmap", data: cmapData, compress: true},
					testTable{tag: "head", data: headData, compress: true},
				)
			},

			assertErr: require.NoError,
			want: func(t *testing.T) []byte {
				t.Helper()
				return slices.Concat(
					[]byte("wOFF"),
					[]byte{0x00, 0x01, 0x00, 0x00}, // flavor
					[]byte{0x00, 0x00, 0x01, 0xa8}, // length: 44 + 2*20 + 20 + 320
					[]byte{0x00, 0x02, 0x00, 0x00}, // numTables, reserved
					[]byte{0x00, 0x00, 0x04, 0xd2}, // totalSfntSize
					[]byte{0x00, 0x01, 0x00, 0x00}, // majorVersion, minorVersion
					make([]byte, 20),               // no metadata and private data
					[]byte("cmap"),
					[]byte{0x00, 0x00, 0x00, 0x54}, // offset: 84
					[]byte{0x00, 0x00, 0x00, 0x11}, // compLength: 17
					[]byte{0x00, 0x00, 0x00, 0x11}, // origLength: 17
					[]byte{0x01, 0x02, 0x03, 0x04}, // origChecksum
					[]byte("head"),
					[]byte{0x00, 0x00, 0x00, 0x68}, // offset: 104
					[]byte{0x00, 0x00, 0x01, 0x40}, // compLength: 320
					[]byte{0x00, 0x00, 0x01, 0x40}, // origLength: 320
					[]byte{0x01, 0x02, 0x03, 0x04}, // origChecksum
					cmapData,
					[]byte{0x00, 0x00, 0x00}, // padding
					headData,
				)
			},
		},
		{
			name: "mixed compressed and raw tables are stored uncompressed",
			font: func(t *testing.T) []byte {
				t.Helper()
				return newWOFF(t, zlib.BestCompression,
					testTable{tag: "glyf", data: glyfData, compress: true},
					testTable{tag: "head", data: headData, compress: true},
				)
			},

			assertErr: require.NoError,
			want: func(t *testing.T) []byte {
				t.Helper()
				return newWOFF(t, 0, testTable{tag: "glyf", data: glyfData}, testTable{tag: "head", data: headData})
			},
		},
		{
			name: "the zlib level does not change the result",
			font: func(t *testing.T) []byte {
				t.Helper()
				return newWOFF(t, zlib.BestSpeed,
					testTable{tag: "glyf", data: glyfData, compress: true},
					testTable{tag: "head", data: headData, compress: true},
				)
			},

			assertErr: require.NoError,
			want: func(t *testing.T) []byte {
				t.Helper()
				return newWOFF(t, 0, testTable{tag: "glyf", data: glyfData}, testTable{tag: "head", data: headData})
			},
		},
		{
			name: "uncompressed font is unchanged",
			font: func(t *testing.T) []byte {
				t.Helper()
				return newWOFF(t, 0, testTable{tag: "glyf", data: glyfData}, testTable{tag: "head", data: headData})
			},

			assertErr: require.NoError,
			want: func(t *testing.T) []byte {
				t.Helper()
				return newWOFF(t, 0, testTable{tag: "glyf", data: glyfData}, testTable{tag: "head", data: headData})
			},
		},
		{
			name: "error - not a WOFF font",
			font: func(t *testing.T) []byte {
				t.Helper()
				return bytes.Repeat([]byte("x"), woffHeaderSize)
			},

			assertErr: require.Error,
			want: func(t *testing.T) []byte {
				t.Helper()
				return nil
			},
		},
		{
			name: "error - metadata",
			font: func(t *testing.T) []byte {
				t.Helper()
				font := newWOFF(t, 0, testTable{tag: "head", data: headData})
				binary.BigEndian.PutUint32(font[28:32], 4)
				return font
			},

			assertErr: require.Error,
			want: func(t *testing.T) []byte {
				t.Helper()
				return nil
			},
		},
		{
			name: "error - truncated table directory",
			font: func(t *testing.T) []byte {
				t.Helper()
				font := newWOFF(t, 0, testTable{tag: "head", data: headData})
				return font[:woffHeaderSize+woffTableDirSize-1]
			},

			assertErr: require.Error,
			want: func(t *testing.T) []byte {
				t.Helper()
				return nil
			},
		},
		{
			name: "error - truncated table",
			font: func(t *testing.T) []byte {
				t.Helper()
				font := newWOFF(t, 0, testTable{tag: "head", data: headData})
				return font[:len(font)-8]
			},

			assertErr: require.Error,
			want: func(t *testing.T) []byte {
				t.Helper()
				return nil
			},
		},
		{
			name: "error - compressed length greater than uncompressed length",
			font: func(t *testing.T) []byte {
				t.Helper()
				font := newWOFF(t, 0, testTable{tag: "head", data: headData})
				binary.BigEndian.PutUint32(font[woffHeaderSize+12:], uint32(len(headData)-1))
				return font
			},

			assertErr: require.Error,
			want: func(t *testing.T) []byte {
				t.Helper()
				return nil
			},
		},
		{
			name: "error - invalid compressed data",
			font: func(t *testing.T) []byte {
				t.Helper()
				font := newWOFF(t, zlib.BestCompression, testTable{tag: "head", data: headData, compress: true})
				copy(font[woffHeaderSize+woffTableDirSize:], "broken")
				return font
			},

			assertErr: require.Error,
			want: func(t *testing.T) []byte {
				t.Helper()
				return nil
			},
		},
		{
			name: "error - uncompressed length does not match",
			font: func(t *testing.T) []byte {
				t.Helper()
				font := newWOFF(t, zlib.BestCompression, testTable{tag: "head", data: headData, compress: true})
				binary.BigEndian.PutUint32(font[woffHeaderSize+12:], uint32(len(headData)+1))
				return font
			},

			assertErr: require.Error,
			want: func(t *testing.T) []byte {
				t.Helper()
				return nil
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			font := tc.font(t)

			// Run test
			got, err := uncompressWOFF(font)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want(t), got, "normalized font")
		})
	}
}

func Test_normalizeSVG(t *testing.T) {
	compressed := newWOFF(t, zlib.BestCompression, testTable{tag: "head", data: headData, compress: true})
	uncompressed := newWOFF(t, 0, testTable{tag: "head", data: headData})

	tests := []struct {
		name string
		svg  []byte

		assertErr require.ErrorAssertionFunc
		want      []byte
	}{
		{
			name: "embedded font is normalized",
			svg:  svgWithFont(compressed),

			assertErr: require.NoError,
			want:      svgWithFont(uncompressed),
		},
		{
			name: "error - svg without font",
			svg:  []byte(`<svg><text>x</text></svg>`),

			assertErr: require.Error,
			want:      nil,
		},
		{
			name: "error - invalid font",
			svg:  []byte(`<svg><style>src: url("data:application/font-woff;base64,AAAA");</style></svg>`),

			assertErr: require.Error,
			want:      nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Run test
			got, err := normalizeSVG(tc.svg)

			// Assert
			tc.assertErr(t, err)
			require.Equal(t, tc.want, got, "normalized svg")
		})
	}
}

func Test_run(t *testing.T) {
	compressed := newWOFF(t, zlib.BestCompression, testTable{tag: "head", data: headData, compress: true})
	uncompressed := newWOFF(t, 0, testTable{tag: "head", data: headData})

	tests := []struct {
		name    string
		content []byte
		args    func(file string) []string

		assertErr require.ErrorAssertionFunc
		want      []byte
	}{
		{
			name:    "file is rewritten",
			content: svgWithFont(compressed),
			args:    func(file string) []string { return []string{file} },

			assertErr: require.NoError,
			want:      svgWithFont(uncompressed),
		},
		{
			name:    "error - no files",
			content: svgWithFont(compressed),
			args:    func(string) []string { return nil },

			assertErr: require.Error,
			want:      svgWithFont(compressed),
		},
		{
			name:    "error - file outside of the directory",
			content: svgWithFont(compressed),
			args:    func(file string) []string { return []string{"../" + file} },

			assertErr: require.Error,
			want:      svgWithFont(compressed),
		},
		{
			name:    "error - missing file",
			content: svgWithFont(compressed),
			args:    func(file string) []string { return []string{file + ".missing"} },

			assertErr: require.Error,
			want:      svgWithFont(compressed),
		},
		{
			name:    "error - invalid font",
			content: []byte(`url("data:application/font-woff;base64,AAAA")`),
			args:    func(file string) []string { return []string{file} },

			assertErr: require.Error,
			want:      []byte(`url("data:application/font-woff;base64,AAAA")`),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Setup
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "graph.svg"), tc.content, 0o644))

			// Run test
			err := run(dir, tc.args("graph.svg"))

			// Assert
			tc.assertErr(t, err)
			got, err := os.ReadFile(filepath.Join(dir, "graph.svg"))
			require.NoError(t, err)
			require.Equal(t, tc.want, got, "file content")
		})
	}
}
