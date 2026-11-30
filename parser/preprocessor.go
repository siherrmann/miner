package parser

import (
	"strings"
)

// Preprocess prepares text for the lexer. For a grammar that says
// `Config = IndentationBased` (Python) it inserts '{' where the indentation
// grows and '}' where it shrinks, so the brace based block matching reads
// indented blocks too; any other text is returned as it is. Blank lines and
// '#' comment lines do not change the indentation.
func Preprocess(text string, rules map[string][]*Rule) string {
	isIndentationBased := false
	if config, ok := rules["Config"]; ok {
		for _, c := range config {
			if len(c.Sequence) > 0 && c.Sequence[0].Target == "IndentationBased" {
				isIndentationBased = true
				break
			}
		}
	}

	if !isIndentationBased {
		return text
	}

	lines := strings.Split(text, "\n")
	var result strings.Builder
	var indentStack []int
	indentStack = append(indentStack, 0)

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			result.WriteString(line)
			result.WriteString("\n")
			continue
		}

		indent := 0
	countIndent:
		for _, ch := range line {
			switch ch {
			case ' ':
				indent++
			case '\t':
				indent += 4 // standard Python tab width
			default:
				break countIndent
			}
		}

		for indent < indentStack[len(indentStack)-1] {
			indentStack = indentStack[:len(indentStack)-1]
			result.WriteString("} \n")
		}

		if indent > indentStack[len(indentStack)-1] {
			indentStack = append(indentStack, indent)
			result.WriteString("{ ")
		}

		result.WriteString(line)
		result.WriteString("\n")
	}

	for len(indentStack) > 1 {
		indentStack = indentStack[:len(indentStack)-1]
		result.WriteString("} \n")
	}

	return result.String()
}
