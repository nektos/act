package common

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLineWriter(t *testing.T) {
	lines := make([]string, 0)
	lineHandler := func(s string) bool {
		lines = append(lines, s)
		return true
	}

	lineWriter := NewLineWriter(lineHandler)

	assert := assert.New(t)
	write := func(s string) {
		n, err := lineWriter.Write([]byte(s))
		assert.NoError(err)
		assert.Equal(len(s), n, s)
	}

	write("hello")
	write(" ")
	write("world!!\nextra")
	write(" line\n and another\nlast")
	write(" line\n")
	write("no newline here...")

	assert.Len(lines, 4)
	assert.Equal("hello world!!\n", lines[0])
	assert.Equal("extra line\n", lines[1])
	assert.Equal(" and another\n", lines[2])
	assert.Equal("last line\n", lines[3])
}

func TestFlushLineWriter(t *testing.T) {
	var lines []string
	writer := NewLineWriter(func(line string) bool {
		lines = append(lines, line)
		return true
	})

	_, err := io.WriteString(writer, "first line\nfinal ")
	require.NoError(t, err)
	_, err = io.WriteString(writer, "line")
	require.NoError(t, err)
	assert.Equal(t, []string{"first line\n"}, lines)

	FlushLineWriter(writer)
	FlushLineWriter(writer)
	assert.Equal(t, []string{"first line\n", "final line"}, lines)
}
