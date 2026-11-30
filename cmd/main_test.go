package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// childEnv marks the test binary started by runMain: it runs main instead of
// the tests.
const childEnv = "MINER_CLI_TEST_CHILD"

func TestMain(m *testing.M) {
	if os.Getenv(childEnv) != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// runMain runs main with args in a child process, because main exits the
// process on an error, and returns what it printed and its exit code.
func runMain(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	// The child writes its coverage counters into the parent's coverage
	// folder, which go test merges into the profile: main's exit counts.
	cmd.Env = append(os.Environ(), childEnv+"=1", "GOCOVERDIR="+flag.Lookup("test.gocoverdir").Value.String())
	cmd.Dir = t.TempDir()
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else {
		require.NoError(t, err)
	}
	return out.String(), errOut.String(), code
}

// Test_main is named with an underscore because TestMain is the hook of the
// testing package, not a test of main.
func Test_main(t *testing.T) {
	t.Run("the help flag prints the grouped commands and exits 0", func(t *testing.T) {
		out, _, code := runMain(t, "--help")
		assert.Equal(t, 0, code)
		assert.Contains(t, out, "miner-cli [command]")
		assert.Contains(t, out, "\n  get ")
	})
	t.Run("an unknown command prints the error and exits 1", func(t *testing.T) {
		_, errOut, code := runMain(t, "frobnicate")
		assert.Equal(t, 1, code)
		assert.Contains(t, errOut, "Error:")
		assert.Contains(t, errOut, "frobnicate")
	})
}
