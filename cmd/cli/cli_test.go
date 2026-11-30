package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/siherrmann/miner/model"
	"github.com/siherrmann/miner/store"
)

// testCLI is a CLI on a fresh project folder with a cache of the test's own,
// writing into the returned buffers, closed when the test ends.
func testCLI(t *testing.T) (*CLI, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	var out, errOut bytes.Buffer
	c := New(strings.NewReader(""), &out, &errOut)
	c.Dir, c.CacheDir = t.TempDir(), t.TempDir()
	t.Cleanup(func() { assert.NoError(t, c.Close(t.Context())) })
	return c, &out, &errOut
}

func TestNew(t *testing.T) {
	t.Run("prints tables by default", func(t *testing.T) {
		assert.Equal(t, OutputTable, New(nil, nil, nil).Output)
	})
}

func TestCLI_addFlags(t *testing.T) {
	t.Run("the flags fill the CLI", func(t *testing.T) {
		c := New(nil, nil, nil)
		f := pflag.NewFlagSet("x", pflag.ContinueOnError)
		c.addFlags(f)
		require.NoError(t, f.Parse([]string{"--store", "s3://b/p", "--s3-path-style", "--data-dir", "state", "--grammars", "a.grammar,b.grammar", "-o", "json"}))
		assert.Equal(t, "s3://b/p", c.Store)
		assert.True(t, c.S3PathStyle)
		assert.Equal(t, "state", c.DataDir)
		assert.Equal(t, []string{"a.grammar", "b.grammar"}, c.Grammars)
		assert.Equal(t, OutputJSON, c.Output)
	})
}

func TestCLI_check(t *testing.T) {
	t.Run("the data folder falls back to the environment", func(t *testing.T) {
		t.Setenv(DataDirEnv, "envstate")
		c := New(nil, nil, nil)
		require.NoError(t, c.check())
		assert.Equal(t, "envstate", c.DataDir)
	})
	t.Run("the flag wins over the environment", func(t *testing.T) {
		t.Setenv(DataDirEnv, "envstate")
		c := New(nil, nil, nil)
		c.DataDir = "flagstate"
		require.NoError(t, c.check())
		assert.Equal(t, "flagstate", c.DataDir)
	})
	t.Run("an unknown output format is refused", func(t *testing.T) {
		c := New(nil, nil, nil)
		c.Output = "yaml"
		assert.ErrorIs(t, c.check(), ErrOutput)
	})
}

func TestCLI_dir(t *testing.T) {
	t.Run("no folder is the working directory", func(t *testing.T) {
		wd, err := os.Getwd()
		require.NoError(t, err)
		got, err := New(nil, nil, nil).dir()
		require.NoError(t, err)
		assert.Equal(t, wd, got)
	})
}

func TestCLI_openStore(t *testing.T) {
	t.Run("without --store the project is the folder on disk", func(t *testing.T) {
		c := New(nil, nil, nil)
		c.Dir = t.TempDir()
		st, id, err := c.openStore(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, st.Close()) })
		assert.Equal(t, "file://"+filepath.ToSlash(c.Dir), id)
	})
	t.Run("an s3 URL names the bucket and the prefix", func(t *testing.T) {
		c := New(nil, nil, nil)
		c.Store, c.S3Endpoint = "s3://bucket/proj", "http://localhost:1"
		st, id, err := c.openStore(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, st.Close()) })
		assert.Equal(t, "s3://http://localhost:1/bucket/proj", id)
	})
	for _, bad := range []string{"https://bucket/proj", "s3:///proj", "s3://user:secret@bucket/proj", "s3://bucket/proj?x=1", "s3://bucket/../x"} {
		t.Run("refuses "+bad, func(t *testing.T) {
			c := New(nil, nil, nil)
			c.Store = bad
			_, _, err := c.openStore(t.Context())
			assert.ErrorIs(t, err, store.ErrBadPath)
			assert.NotContains(t, err.Error(), "secret", "a password is never repeated")
		})
	}
}

func TestCLI_Miner(t *testing.T) {
	t.Run("opens the miner once per run", func(t *testing.T) {
		c, _, _ := testCLI(t)
		a, err := c.Miner(t.Context())
		require.NoError(t, err)
		b, err := c.Miner(t.Context())
		require.NoError(t, err)
		assert.Same(t, a, b)
	})
	t.Run("without --cache-dir the cache is the project's default", func(t *testing.T) {
		c, _, _ := testCLI(t)
		c.CacheDir = ""
		_, err := c.Miner(t.Context())
		assert.NoError(t, err)
	})
	t.Run("a store that does not open is the error", func(t *testing.T) {
		c, _, _ := testCLI(t)
		c.Store = "ftp://x"
		_, err := c.Miner(t.Context())
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
}

func TestCLI_Close(t *testing.T) {
	t.Run("closes the miner and the next Miner opens it anew", func(t *testing.T) {
		c, _, _ := testCLI(t)
		a, err := c.Miner(t.Context())
		require.NoError(t, err)
		require.NoError(t, c.Close(t.Context()))
		b, err := c.Miner(t.Context())
		require.NoError(t, err)
		assert.NotSame(t, a, b)
	})
	t.Run("a run that opened nothing closes nothing", func(t *testing.T) {
		assert.NoError(t, New(nil, nil, nil).Close(t.Context()))
	})
}

func TestCLI_Path(t *testing.T) {
	c := New(nil, nil, nil)
	c.Dir = t.TempDir()
	t.Run("a relative path is relative to the project root", func(t *testing.T) {
		got, err := c.Path(filepath.Join("a", "b.go"))
		require.NoError(t, err)
		assert.Equal(t, "a/b.go", got)
	})
	t.Run("an absolute path inside the project is made relative", func(t *testing.T) {
		got, err := c.Path(filepath.Join(c.Dir, "a", "b.go"))
		require.NoError(t, err)
		assert.Equal(t, "a/b.go", got)
	})
	t.Run("an absolute path outside the project is refused", func(t *testing.T) {
		_, err := c.Path(filepath.Join(filepath.Dir(c.Dir), "elsewhere.go"))
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
	t.Run("an absolute path is refused for a project in a bucket", func(t *testing.T) {
		s3 := New(nil, nil, nil)
		s3.Store = "s3://b/p"
		_, err := s3.Path(filepath.Join(c.Dir, "a.go"))
		assert.ErrorIs(t, err, store.ErrBadPath)
	})
}

func TestCLI_Text(t *testing.T) {
	t.Run("the value without stdin", func(t *testing.T) {
		got, err := New(strings.NewReader("in"), nil, nil).Text("v", false)
		require.NoError(t, err)
		assert.Equal(t, "v", got)
	})
	t.Run("stdin", func(t *testing.T) {
		got, err := New(strings.NewReader("in"), nil, nil).Text("", true)
		require.NoError(t, err)
		assert.Equal(t, "in", got)
	})
	t.Run("both are refused", func(t *testing.T) {
		_, err := New(strings.NewReader("in"), nil, nil).Text("v", true)
		assert.ErrorIs(t, err, model.ErrInvalid)
	})
}

func TestDone_String(t *testing.T) {
	t.Run("verb, kind and key", func(t *testing.T) {
		assert.Equal(t, "deleted file a.go", Done{Verb: Delete, Kind: "file", Key: "a.go"}.String())
	})
	t.Run("a direct verb without a key", func(t *testing.T) {
		assert.Equal(t, "indexed", Done{Verb: Index}.String())
	})
}

func TestDone_Keys(t *testing.T) {
	t.Run("the key", func(t *testing.T) {
		assert.Equal(t, []string{"a.go"}, Done{Key: "a.go"}.Keys())
	})
	t.Run("no key no keys", func(t *testing.T) {
		assert.Nil(t, Done{Verb: Index}.Keys())
	})
}

// rows is a result of the tests with a table and keys.
type rows [][]string

func (r rows) Columns() []string { return []string{"name", "size"} }
func (r rows) Rows() [][]string  { return r }
func (r rows) Keys() []string {
	var keys []string
	for _, row := range r {
		keys = append(keys, row[0])
	}
	return keys
}

// text is a result of the tests that prints as its text.
type text string

func (s text) String() string { return string(s) }

func TestPrint(t *testing.T) {
	print := func(t *testing.T, output string, v any) (string, error) {
		t.Helper()
		var out bytes.Buffer
		c := New(nil, &out, nil)
		c.Output = output
		err := Print(c, v)
		return out.String(), err
	}
	tests := []struct {
		name, output string
		v            any
		want         string
	}{
		{"a table in aligned columns", OutputTable, rows{{"a.go", "1"}, {"longer.go", "22"}}, "NAME       SIZE\na.go       1\nlonger.go  22\n"},
		{"an empty table prints nothing", OutputTable, rows{}, ""},
		{"a text ends with a line break", OutputTable, text("hello"), "hello\n"},
		{"anything else is JSON", OutputTable, map[string]int{"n": 1}, "{\n  \"n\": 1\n}\n"},
		{"json", OutputJSON, rows{{"a.go", "1"}}, "[\n  [\n    \"a.go\",\n    \"1\"\n  ]\n]\n"},
		{"id prints the keys one per line", OutputID, rows{{"a.go", "1"}, {"b.go", "2"}}, "a.go\nb.go\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := print(t, tt.output, tt.v)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
	t.Run("id of a result without keys is refused", func(t *testing.T) {
		_, err := print(t, OutputID, text("x"))
		assert.ErrorIs(t, err, ErrOutput)
	})
}

func TestPrintJSON(t *testing.T) {
	t.Run("indented with a final line break", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, printJSON(&out, []int{1}))
		assert.Equal(t, "[\n  1\n]\n", out.String())
	})
}

func TestPrintTable(t *testing.T) {
	t.Run("a tab or a line break in a cell keeps the columns", func(t *testing.T) {
		var out bytes.Buffer
		require.NoError(t, printTable(&out, rows{{"a\tb", "1\n2"}}))
		assert.Equal(t, "NAME  SIZE\na b   1 2\n", out.String())
	})
}

func TestCLI_printDiagnostics(t *testing.T) {
	t.Run("a run without a miner prints nothing", func(t *testing.T) {
		c, _, errOut := testCLI(t)
		require.NoError(t, c.printDiagnostics(t.Context()))
		assert.Empty(t, errOut.String())
	})
	t.Run("a run that wrote clean files prints nothing", func(t *testing.T) {
		c, _, errOut := testCLI(t)
		_, err := c.Miner(t.Context())
		require.NoError(t, err)
		require.NoError(t, c.printDiagnostics(t.Context()))
		assert.Empty(t, errOut.String())
	})
	t.Run("a file written broken is reported on stderr once", func(t *testing.T) {
		c, out, errOut := testCLI(t)
		m, err := c.Miner(t.Context())
		require.NoError(t, err)
		_, err = m.Index(t.Context(), &model.Index{}, nil)
		require.NoError(t, err)
		_, err = m.CreateFile(t.Context(), &model.File{Path: "a.go", Content: "package main\n\nfunc x() { y := \"oops }\n"})
		require.NoError(t, err)
		require.NoError(t, c.printDiagnostics(t.Context()))
		assert.Contains(t, errOut.String(), "The edit was applied, but a.go does not parse cleanly now:")
		assert.Empty(t, out.String())
		errOut.Reset()
		require.NoError(t, c.printDiagnostics(t.Context()))
		assert.Empty(t, errOut.String())
	})
}

func TestDiagnosticsText(t *testing.T) {
	syntax := model.Diagnostic{Path: "a.go", Line: 3, Column: 2, Message: "expected }"}
	typed := model.Diagnostic{Path: "b.go", Line: 7, Message: "undefined: x"}
	t.Run("one file is named singular with the command that reads it", func(t *testing.T) {
		got := diagnosticsText([]model.Diagnostic{syntax})
		assert.Equal(t, "The edit was applied, but a.go does not parse cleanly now:\n  a.go:3:2: expected }\n"+
			"If that is not what you intended, read the file again ("+Self+" get file a.go) and fix what is wrong.\n", got)
	})
	t.Run("several files are sorted and named once each", func(t *testing.T) {
		got := diagnosticsText([]model.Diagnostic{typed, syntax, syntax})
		assert.Contains(t, got, "but a.go, b.go do not parse")
	})
	t.Run("a long list is cut and says how many more", func(t *testing.T) {
		var many []model.Diagnostic
		for i := range maxDiagnostics + 3 {
			many = append(many, model.Diagnostic{Path: "a.go", Line: i + 1, Message: "m"})
		}
		got := diagnosticsText(many)
		assert.Equal(t, maxDiagnostics, strings.Count(got, "a.go:"))
		assert.Contains(t, got, fmt.Sprintf("  ... and %d more\n", 3))
	})
}

// errTest is the error of the failing commands of the tests.
var errTest = errors.New("test failure")
