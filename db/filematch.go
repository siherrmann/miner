package db

import (
	"fmt"
	"regexp"
	"strings"
)

// extensionOnly is a pattern that is only a file extension (.md).
var extensionOnly = regexp.MustCompile(`^\.[A-Za-z0-9_+-]+$`)

// FileMatcher turns the pattern of a file search into a test on a relative path. It is
// case-insensitive, because a file name is looked for by what it is called, not by how it is
// spelled:
//
//	.md            the extension: every file whose name ends in .md
//	*.test.go      a glob on the file name (* any characters except /, ? one character, ** across folders)
//	core/*/run.go  a glob on the whole path, when the pattern has a /
//	readme         a part of the path: every file whose path contains it
func FileMatcher(pattern string) (func(rel string) bool, error) {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return nil, fmt.Errorf("a file search needs a name, an extension (.md) or a glob (*.json)")
	}
	switch {
	case extensionOnly.MatchString(p):
		return func(rel string) bool { return strings.HasSuffix(strings.ToLower(rel), p) }, nil
	case strings.ContainsAny(p, "*?["):
		re, err := globRegexp(p)
		if err != nil {
			return nil, fmt.Errorf("not a valid glob %q: %w", pattern, err)
		}
		whole := strings.Contains(p, "/")
		return func(rel string) bool {
			rel = strings.ToLower(rel)
			if !whole {
				rel = rel[strings.LastIndex(rel, "/")+1:]
			}
			return re.MatchString(rel)
		}, nil
	}
	return func(rel string) bool { return strings.Contains(strings.ToLower(rel), p) }, nil
}

// globRegexp compiles a glob: ** crosses folders, * does not, ? is one character, [..] a class.
func globRegexp(glob string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(glob); i++ {
		switch c := glob[i]; c {
		case '*':
			if i+1 < len(glob) && glob[i+1] == '*' {
				i++
				if i+1 < len(glob) && glob[i+1] == '/' { // **/ also matches no folder at all
					i++
					b.WriteString("(?:.*/)?")
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '[':
			j := strings.IndexByte(glob[i:], ']')
			if j < 0 {
				return nil, fmt.Errorf("[ without ]")
			}
			b.WriteString(glob[i : i+j+1])
			i += j
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}
