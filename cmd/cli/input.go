package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"

	"github.com/siherrmann/miner/model"
)

// ErrNoInput is returned by Input when neither --from nor --stdin, or both,
// are given.
var ErrNoInput = errors.New("give the input: --from <file>, or --stdin")

// ErrTooLong is returned (wrapped) by ReadLines and ReadBounded for an input
// longer than its bound.
var ErrTooLong = errors.New("the input is longer than allowed")

// FolderFlag registers --dir on dir: the folder that was indexed, which the
// catalog paths of the knowledge commands are relative to.
func FolderFlag(f *pflag.FlagSet, dir *string) {
	f.StringVar(dir, "dir", "", "the folder that was indexed, the catalog paths are relative to it (default the project root)")
}

// Folder is the folder arg of the knowledge workspace: a path of the project
// as c.Path makes it, cleaned the way the catalog keys its folders ("" for the
// project root).
func (c *CLI) Folder(arg string) (string, error) {
	p, err := c.Path(arg)
	if err != nil {
		return "", err
	}
	if strings.Contains(p, "\x00") {
		return "", fmt.Errorf("%w: the folder %q holds a NUL byte", model.ErrInvalid, p)
	}
	return strings.TrimPrefix(path.Clean("/"+p), "/"), nil
}

// InputFlags registers --from and --stdin on from and stdin: where a create
// command reads what it hands in.
func InputFlags(f *pflag.FlagSet, from *string, stdin *bool, what string) {
	f.StringVar(from, "from", "", "read "+what+" from this file on this machine")
	f.BoolVar(stdin, "stdin", false, "read "+what+" from stdin")
}

// Input opens what a create command reads: the file from on this machine
// (made absolute like the project folder, so a relative one is relative to the
// working folder), or with stdin the standard input of c, exactly one of them.
// The caller closes it.
func (c *CLI) Input(from string, stdin bool) (io.ReadCloser, error) {
	switch {
	case stdin && from == "":
		return io.NopCloser(c.In), nil
	case !stdin && from != "":
		p, err := filepath.Abs(from)
		if err != nil {
			return nil, fmt.Errorf("the input: %w", err)
		}
		f, err := os.Open(p) // #nosec G304 -- --from names a file the user picks on purpose, read with the user's own rights
		if err != nil {
			return nil, fmt.Errorf("the input: %w", err)
		}
		return f, nil
	}
	return nil, fmt.Errorf("%w: %w", model.ErrInvalid, ErrNoInput)
}

// ReadLines reads r as JSON Lines: it calls fn with every line that is not
// blank and its number (from 1), one line at a time, so an input of any size
// never sits in memory at once. A line longer than maxLine bytes ends the read
// with ErrTooLong before fn sees it. line is only valid until fn returns.
func ReadLines(r io.Reader, maxLine int, fn func(n int, line []byte) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, min(64<<10, maxLine)), maxLine)
	n := 0
	for sc.Scan() {
		n++
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if err := fn(n, line); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
	}
	switch err := sc.Err(); {
	case errors.Is(err, bufio.ErrTooLong):
		return fmt.Errorf("line %d: %w (%d bytes)", n+1, ErrTooLong, maxLine)
	case err != nil:
		return fmt.Errorf("line %d: %w", n+1, err)
	}
	return nil
}

// ReadBounded reads all of r, at most maxBytes: a longer input is ErrTooLong,
// and nothing past the bound is read.
func ReadBounded(r io.Reader, maxBytes int) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, int64(maxBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("the input: %w", err)
	}
	if len(raw) > maxBytes {
		return nil, fmt.Errorf("the input: %w (%d bytes)", ErrTooLong, maxBytes)
	}
	return raw, nil
}

// DecodeJSON decodes raw into v strictly: one JSON value, no field v does not
// have, nothing after it.
func DecodeJSON(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%w: decode: %w", model.ErrInvalid, err)
	}
	if len(bytes.TrimSpace(raw[dec.InputOffset():])) > 0 {
		return fmt.Errorf("%w: decode: data after the JSON value", model.ErrInvalid)
	}
	return nil
}
