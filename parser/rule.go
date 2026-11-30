package parser

import (
	"strings"
)

// Step is one element of a rule's sequence: Target is the literal token to
// match or a token class (Ident, String, Signature, BLOCK_START), Capture the
// name its value is kept under ("Name" in `Name:Ident`), "" for none.
type Step struct {
	Capture string
	Target  string
}

// Rule is one alternative of a grammar rule: the line `Name = step step ...`.
// Several lines with the same name are alternatives tried in order.
type Rule struct {
	Name     string
	Sequence []Step
}

// parseGrammarText compiles the text of a .grammar file into its rules, keyed by
// rule name. Lines without "=" and "//" comment lines are skipped; a quoted
// token is a literal, `Capture:Target` captures. Recover lines may start with
// skip_until, which is dropped.
func parseGrammarText(text string) map[string][]*Rule {
	rules := make(map[string][]*Rule)
	lines := strings.Split(text, "\n")

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "//") {
			continue
		}

		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}

		ruleName := strings.TrimSpace(parts[0])
		sequenceStr := strings.TrimSpace(parts[1])

		var seq []Step

		if ruleName == "Recover" {
			for _, t := range strings.Fields(strings.TrimPrefix(sequenceStr, "skip_until ")) {
				seq = append(seq, Step{Target: strings.Trim(t, "\"")})
			}
		} else {
			tokens := strings.Fields(sequenceStr)
			for _, tok := range tokens {
				tok = strings.TrimSpace(tok)

				capture := ""
				target := tok

				if strings.Contains(tok, ":") && !strings.HasPrefix(tok, "\"") {
					p := strings.SplitN(tok, ":", 2)
					capture = p[0]
					target = p[1]
				}

				if len(target) >= 2 && strings.HasPrefix(target, "\"") && strings.HasSuffix(target, "\"") {
					target = target[1 : len(target)-1]
				}

				seq = append(seq, Step{Capture: capture, Target: target})
			}
		}

		rules[ruleName] = append(rules[ruleName], &Rule{
			Name:     ruleName,
			Sequence: seq,
		})
	}
	return rules
}
