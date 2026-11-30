package cli

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
)

func TestFolderFlag(t *testing.T) {
	t.Run("registers --dir", func(t *testing.T) {
		f := pflag.NewFlagSet("x", pflag.ContinueOnError)
		var dir string
		FolderFlag(f, &dir)
		require.NoError(t, f.Parse([]string{"--dir", "docs"}))
		assert.Equal(t, "docs", dir)
	})
}

func TestCLI_Folder(t *testing.T) {
	c := New(nil, io.Discard, io.Discard)
	for name, tt := range map[string]struct{ arg, want string }{
		"the root is empty":            {arg: "", want: ""},
		"a dot is the root":            {arg: ".", want: ""},
		"a folder is cleaned":          {arg: "docs/./guide/", want: "docs/guide"},
		"a climb stays inside the top": {arg: "../docs", want: "docs"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := c.Folder(tt.arg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	t.Run("a NUL byte is refused", func(t *testing.T) {
		_, err := c.Folder("a\x00b")
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestInputFlags(t *testing.T) {
	t.Run("registers --from and --stdin", func(t *testing.T) {
		f := pflag.NewFlagSet("x", pflag.ContinueOnError)
		var from string
		var stdin bool
		InputFlags(f, &from, &stdin, "the lines")
		require.NoError(t, f.Parse([]string{"--from", "in.jsonl", "--stdin"}))
		assert.Equal(t, "in.jsonl", from)
		assert.True(t, stdin)
	})
}

func TestCLI_Input(t *testing.T) {
	c := New(strings.NewReader("from stdin"), io.Discard, io.Discard)

	t.Run("a file is opened", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "in.jsonl")
		require.NoError(t, os.WriteFile(p, []byte("{}\n"), 0o600))
		r, err := c.Input(p, false)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, r.Close()) })
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, "{}\n", string(got))
	})
	t.Run("a relative file is relative to the working folder", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "in.jsonl"), []byte("{}\n"), 0o600))
		t.Chdir(dir)
		r, err := c.Input("in.jsonl", false)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, r.Close()) })
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, "{}\n", string(got))
	})
	t.Run("--stdin reads the standard input of the run", func(t *testing.T) {
		r, err := c.Input("", true)
		require.NoError(t, err)
		got, err := io.ReadAll(r)
		require.NoError(t, err)
		assert.Equal(t, "from stdin", string(got))
		assert.NoError(t, r.Close())
	})
	t.Run("neither or both is an error", func(t *testing.T) {
		_, err := c.Input("", false)
		assert.ErrorIs(t, err, ErrNoInput)
		_, err = c.Input("in.jsonl", true)
		assert.ErrorIs(t, err, ErrNoInput)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
	t.Run("a missing file is an error", func(t *testing.T) {
		_, err := c.Input(filepath.Join(t.TempDir(), "missing"), false)
		assert.ErrorIs(t, err, os.ErrNotExist)
	})
}

func TestReadLines(t *testing.T) {
	collect := func(in string, maxLine int) ([]string, []int, error) {
		var lines []string
		var nums []int
		err := ReadLines(strings.NewReader(in), maxLine, func(n int, line []byte) error {
			lines, nums = append(lines, string(line)), append(nums, n)
			return nil
		})
		return lines, nums, err
	}

	t.Run("every line that is not blank, with its number", func(t *testing.T) {
		lines, nums, err := collect("{\"a\":1}\n\n  \n{\"b\":2}\r\n{\"c\":3}", 64)
		require.NoError(t, err)
		assert.Equal(t, []string{`{"a":1}`, `{"b":2}`, `{"c":3}`}, lines)
		assert.Equal(t, []int{1, 4, 5}, nums)
	})
	t.Run("a line over the bound ends the read before it is handed out", func(t *testing.T) {
		lines, _, err := collect("short\n"+strings.Repeat("x", 100)+"\nafter\n", 32)
		assert.ErrorIs(t, err, ErrTooLong)
		assert.ErrorContains(t, err, "line 2")
		assert.Equal(t, []string{"short"}, lines)
	})
	t.Run("the error of fn names the line", func(t *testing.T) {
		boom := errors.New("boom")
		err := ReadLines(strings.NewReader("a\nb\n"), 64, func(n int, line []byte) error {
			if n == 2 {
				return boom
			}
			return nil
		})
		assert.ErrorIs(t, err, boom)
		assert.ErrorContains(t, err, "line 2")
	})
}

func FuzzReadLines(f *testing.F) {
	f.Add([]byte("{\"a\":1}\n\n{\"b\":2}\r\n"), 16)
	f.Add([]byte(strings.Repeat("x", 100)), 8)
	f.Fuzz(func(t *testing.T, in []byte, maxLine int) {
		maxLine = 1 + int(uint(maxLine)%4096)
		_ = ReadLines(strings.NewReader(string(in)), maxLine, func(n int, line []byte) error {
			assert.Positive(t, n)
			assert.LessOrEqual(t, len(line), maxLine, "a line is bounded")
			assert.NotEmpty(t, line)
			return nil
		})
	})
}

func TestReadBounded(t *testing.T) {
	t.Run("reads an input up to the bound", func(t *testing.T) {
		got, err := ReadBounded(strings.NewReader("{\n  \"a\": 7\n}\n"), 16)
		require.NoError(t, err)
		assert.Equal(t, "{\n  \"a\": 7\n}\n", string(got))
	})
	t.Run("an input over the bound is refused", func(t *testing.T) {
		_, err := ReadBounded(strings.NewReader(strings.Repeat(" ", 17)), 16)
		assert.ErrorIs(t, err, ErrTooLong)
	})
}

func TestDecodeJSON(t *testing.T) {
	type obj struct {
		A int `json:"a"`
	}

	t.Run("one known value decodes", func(t *testing.T) {
		var v obj
		require.NoError(t, DecodeJSON([]byte(` {"a": 3} `), &v))
		assert.Equal(t, 3, v.A)
	})
	for name, in := range map[string]string{
		"an unknown field is refused":     `{"a": 1, "b": 2}`,
		"a second value is refused":       `{"a": 1} {"a": 2}`,
		"data after the value is refused": `{"a": 1}]`,
		"a broken value is refused":       `{"a": `,
		"a wrong type is refused":         `{"a": "x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			var v obj
			assert.ErrorIs(t, DecodeJSON([]byte(in), &v), model.ErrInvalid)
		})
	}
}
