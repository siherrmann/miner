package parser

// Outline grammars: the line-oriented, hierarchical counterpart of the
// token-based code grammars in engine.go.
//
// The code grammars match token sequences for "func", "type" and friends and
// cannot express what a prose document needs: a line-anchored pattern with a
// regular expression and a nesting level taken from the length of a capture
// ('###' is level 3). An outline grammar describes only the heading structure
// of a text; all running text is free text (a statute is such a text like any
// other: nothing in this file knows what a law, a citation or a noise word is).
//
// A grammar file is an outline grammar when it contains the line
// "Outline = true". Directives (one per line, '//' starts a comment; values are
// separated by spaces, a value in `backticks` is a raw string, usually a
// regular expression):
//
//	Extensions  = ".md"           extensions the grammar handles (longest suffix wins)
//	Extends     = ".md"           inherit every directive of that grammar first
//	FrontMatter = `re`            delimiter line of a key: value block at the top
//	Heading     = `re` level=len(1) title=2
//	                              heading line; level = length of group 1 (or
//	                              group(n)=integer); title = group n
//
// The result is a tree of sections of dynamic depth.

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// errUnknownBase is the error of a grammar whose Extends names a grammar not
// compiled yet; the engine retries it after the others.
var errUnknownBase = errors.New("unknown base grammar")

// OutlineGrammar is a compiled outline grammar.
type OutlineGrammar struct {
	Exts        []string       // extensions the grammar handles (".md")
	Extends     string         // extension of the grammar it inherits from, "" for none
	FrontMatter *regexp.Regexp // delimiter line of the front matter block, nil for none
	Heading     *regexp.Regexp // a heading line
	LevelGroup  int            // group whose length is the level (0 = unset)
	LevelIsLen  bool           // true: len(group); false: integer value of the group
	TitleGroup  int            // group holding the title
	// Plain marks the grammar of a text that has no structure we know: no headings, no front
	// matter, and nothing in it is a fence (a ``` in a plain file is text). It is what
	// Engine.OutlineOrPlain returns for a file no grammar claims, so that every text file of a
	// project has atoms.
	Plain bool
}

// Section is one heading of the outline and the text up to the next heading of
// the same or a shallower level.
type Section struct {
	ID        int    // index in OutlineDoc.Sections
	Level     int    // nesting level the grammar gives the heading
	Title     string // heading text
	Parent    int    // ID of the enclosing section, -1 for top level
	Start     int    // byte offsets [Start, End)
	End       int
	StartLine int // 1-based
	EndLine   int
}

// OutlineDoc is the parse result of one document.
type OutlineDoc struct {
	Sections []Section // in document order
	Lines    int       // number of lines of the document
}

// IsOutline reports whether grammar text declares itself an outline grammar.
func IsOutline(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		if l == "Outline = true" {
			return true
		}
	}
	return false
}

// splitValues splits a directive value into fields; `raw` and "quoted"
// values stay together, key=`value` is kept as one field.
func splitValues(s string) ([]string, error) {
	var out []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' {
			if s[i] == '`' {
				j := strings.IndexByte(s[i+1:], '`')
				if j < 0 {
					return nil, fmt.Errorf("unterminated ` in %q", s)
				}
				i += j + 2
				continue
			}
			if s[i] == '"' {
				j := i + 1
				for j < len(s) && s[j] != '"' {
					if s[j] == '\\' {
						j++
					}
					j++
				}
				if j >= len(s) {
					return nil, fmt.Errorf("unterminated \" in %q", s)
				}
				i = j + 1
				continue
			}
			i++
		}
		out = append(out, s[start:i])
	}
	return out, nil
}

// unquote strips the backticks of a raw value and unquotes a "quoted" one (a
// quoted value with invalid escapes only loses its quotes); others stay as they
// are.
func unquote(v string) string {
	if len(v) >= 2 && v[0] == '`' && v[len(v)-1] == '`' {
		return v[1 : len(v)-1]
	}
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		if u, err := strconv.Unquote(v); err == nil {
			return u
		}
		return v[1 : len(v)-1]
	}
	return v
}

// option returns the value of key=`...` among fields.
func option(fields []string, key string) (string, bool) {
	for _, f := range fields {
		if strings.HasPrefix(f, key+"=") {
			return unquote(f[len(key)+1:]), true
		}
	}
	return "", false
}

// ParseOutlineGrammar compiles outline grammar text. base resolves Extends
// (nil if the grammar has none).
func ParseOutlineGrammar(text string, base func(ext string) (*OutlineGrammar, bool)) (*OutlineGrammar, error) {
	g := &OutlineGrammar{}
	type dir struct {
		name   string
		fields []string
		line   int
	}
	var dirs []dir
	for n, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}
		name, rest, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: expected 'Name = value'", n+1)
		}
		name = strings.TrimSpace(name)
		fields, err := splitValues(strings.TrimSpace(rest))
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		dirs = append(dirs, dir{name, fields, n + 1})
	}
	// Extends first, so own directives refine the inherited ones.
	for _, d := range dirs {
		if d.name == "Extends" && len(d.fields) == 1 && base != nil {
			parent, ok := base(unquote(d.fields[0]))
			if !ok {
				return nil, fmt.Errorf("line %d: %w %s", d.line, errUnknownBase, d.fields[0])
			}
			g.inherit(parent)
			g.Extends = unquote(d.fields[0])
		}
	}
	re := func(d dir, v string) (*regexp.Regexp, error) {
		r, err := regexp.Compile(unquote(v))
		if err != nil {
			return nil, fmt.Errorf("line %d: %s: %w", d.line, d.name, err)
		}
		return r, nil
	}
	group := func(d dir, key, v string) (int, error) {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return 0, fmt.Errorf("line %d: %s: %s=%s is not a group number", d.line, d.name, key, v)
		}
		return n, nil
	}
	for _, d := range dirs {
		f := d.fields
		need := func(n int) error {
			if len(f) < n {
				return fmt.Errorf("line %d: %s needs %d values", d.line, d.name, n)
			}
			return nil
		}
		var err error
		switch d.name {
		case "Extensions":
			g.Exts = nil
			for _, x := range f {
				g.Exts = append(g.Exts, unquote(x))
			}
		case "Outline", "Extends":
		case "FrontMatter":
			if err = need(1); err == nil {
				g.FrontMatter, err = re(d, f[0])
			}
		case "Heading":
			if err = need(1); err != nil {
				break
			}
			if g.Heading, err = re(d, f[0]); err != nil {
				break
			}
			g.LevelGroup, g.LevelIsLen, g.TitleGroup = 1, true, 2
			if v, ok := option(f, "level"); ok {
				g.LevelIsLen = strings.HasPrefix(v, "len(")
				if g.LevelIsLen {
					v = strings.TrimSuffix(strings.TrimPrefix(v, "len("), ")")
				}
				if g.LevelGroup, err = group(d, "level", v); err != nil {
					break
				}
			}
			if v, ok := option(f, "title"); ok {
				g.TitleGroup, err = group(d, "title", v)
			}
		default:
			err = fmt.Errorf("line %d: unknown directive %q", d.line, d.name)
		}
		if err != nil {
			return nil, err
		}
	}
	if g.Heading == nil {
		return nil, fmt.Errorf("outline grammar has no Heading directive")
	}
	return g, nil
}

// inherit copies the front matter and heading directives of p, the grammar g
// extends; the extensions stay g's own.
func (g *OutlineGrammar) inherit(p *OutlineGrammar) {
	g.FrontMatter, g.Heading = p.FrontMatter, p.Heading
	g.LevelGroup, g.LevelIsLen, g.TitleGroup = p.LevelGroup, p.LevelIsLen, p.TitleGroup
}

// ParseOutline splits text into the sections of its headings.
func (g *OutlineGrammar) ParseOutline(text string) *OutlineDoc {
	doc := &OutlineDoc{}
	lines := strings.SplitAfter(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	doc.Lines = len(lines)

	type frame struct{ level, id int }
	var stack []frame
	secs := &doc.Sections
	inFence := false
	inFront := false
	frontDone := g.FrontMatter == nil
	off := 0
	for i, raw := range lines {
		start := off
		off += len(raw)
		line := strings.TrimRight(raw, "\r\n")
		no := i + 1
		if !frontDone {
			if i == 0 && g.FrontMatter.MatchString(line) {
				inFront = true
				continue
			}
			if inFront {
				if g.FrontMatter.MatchString(line) {
					inFront, frontDone = false, true
				}
				continue
			}
			frontDone = true
		}
		if g.Plain {
			continue // no headings, no fences: the document is free text
		}
		if strings.HasPrefix(strings.TrimSpace(line), "```") || strings.HasPrefix(strings.TrimSpace(line), "~~~") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		m := g.Heading.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		level := 1
		if g.LevelGroup < len(m) {
			if g.LevelIsLen {
				level = len(m[g.LevelGroup])
			} else if n, err := strconv.Atoi(m[g.LevelGroup]); err == nil {
				level = n
			}
		}
		title := ""
		if g.TitleGroup < len(m) {
			title = strings.TrimSpace(m[g.TitleGroup])
		}
		for len(stack) > 0 && stack[len(stack)-1].level >= level {
			stack = stack[:len(stack)-1]
		}
		parent := -1
		if len(stack) > 0 {
			parent = stack[len(stack)-1].id
		}
		s := Section{ID: len(*secs), Level: level, Title: title, Parent: parent, Start: start, StartLine: no}
		*secs = append(*secs, s)
		stack = append(stack, frame{level, s.ID})
	}
	// a heading ends where the next heading of <= level starts
	total := off
	for i := range *secs {
		s := &(*secs)[i]
		s.End, s.EndLine = total, doc.Lines
		for j := i + 1; j < len(*secs); j++ {
			if n := (*secs)[j]; n.Level <= s.Level {
				s.End, s.EndLine = n.Start, n.StartLine-1
				break
			}
		}
	}
	return doc
}
