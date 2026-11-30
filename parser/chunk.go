package parser

import (
	"fmt"
	"strings"
	"text/scanner"

	"github.com/siherrmann/miner/model"
)

// topLevelRules are the rules ParseChunk tries at every top-level position, in
// this order; the first one that matches wins.
var topLevelRules = []string{"Struct", "Interface", "Function", "Method", "KernelFunction", "VertexFunction", "FragmentFunction", "InlineFunction"}

// ParseChunk cuts text, the content of a file with the extension ext (".go"),
// into the nodes its grammar declares and the call edges found in their bodies.
// It never fails on malformed text: what no rule matches is skipped up to the
// grammar's next Recover sync point, and lexer problems are kept for
// TakeProblems.
func (e *Engine) ParseChunk(text string, ext string) ([]*model.Node, []*model.Edge, error) {
	rules, ok := e.Grammars[ext]
	if !ok {
		return nil, nil, fmt.Errorf("unsupported file extension: %w", ErrUnsupportedExtension(ext))
	}

	lex := NewLexer(Preprocess(text, rules), rules)
	e.noteProblems(lex, rules)
	var nodes []*model.Node
	var edges []*model.Edge

	for lex.Peek().Type != scanner.EOF {
		matched := false
		for _, name := range topLevelRules {
			if newNodes, newEdges, err := e.matchRule(lex, rules, name); err == nil && newNodes != nil {
				nodes = append(nodes, newNodes...)
				edges = append(edges, newEdges...)
				matched = true
				break
			}
		}
		if !matched {
			e.recoverIsland(lex, rules)
		}
	}
	return nodes, edges, nil
}

// matchRule tries the alternatives of the rule ruleName at the lexer's position
// and returns the node of the first that matches, followed by the nodes nested
// in its body (the methods of a type), and the call edges of the body. When no
// alternative matches, the lexer is back where it started and the error says
// why the last one failed.
func (e *Engine) matchRule(lex *Lexer, rules map[string][]*Rule, ruleName string) ([]*model.Node, []*model.Edge, error) {
	ruleGroup, ok := rules[ruleName]
	if !ok || len(ruleGroup) == 0 {
		return nil, nil, fmt.Errorf("rule %s not found", ruleName)
	}

	startPos := lex.Position()
	var lastErr error

	for _, rule := range ruleGroup {
		lex.SetPosition(startPos)

		nodeType := "unknown"
		if ruleName == "Function" || ruleName == "Method" {
			nodeType = "func"
		} else if ruleName == "Struct" {
			nodeType = "type"
		} else if ruleName == "Interface" {
			nodeType = "interface"
		} else if ruleName == "KernelFunction" || ruleName == "VertexFunction" || ruleName == "FragmentFunction" || ruleName == "InlineFunction" {
			nodeType = "kernel"
		}

		currentNode := &model.Node{
			Type:             nodeType,
			Line:             lex.Line(),
			CommentStartLine: lex.Peek().CommentStartLine,
			CommentEndLine:   lex.Peek().CommentEndLine,
			Metadata:         make(map[string]string),
		}

		captures := make(map[string]string)
		var edges []*model.Edge
		var nestedNodes []*model.Node
		ruleMatched := true
		var endLine int
		bodyDoc := ruleDeclaresBodyDoc(rule)

		for _, step := range rule.Sequence {
			if step.Capture == "Doc" {
				continue
			} else if step.Target == "Ident" {
				tok := lex.Next()
				if tok.Type != scanner.Ident {
					ruleMatched = false
					lastErr = fmt.Errorf("expected Ident, got %s", tok.Value)
					break
				}
				if step.Capture != "" {
					captures[step.Capture] = tok.Value
					if step.Capture == "Name" {
						currentNode.Name = tok.Value
					} else if step.Capture == "ReceiverType" {
						currentNode.Scope = tok.Value
					}
				}
			} else if step.Target == "Signature" {
				sig := ""
				parenDepth := 0
				recoverRules, hasRecover := rules["Recover"]

				for {
					tok := lex.Peek()
					if tok.Type == scanner.EOF || tok.Value == "BLOCK_START" {
						break
					}

					if tok.Value == "(" {
						parenDepth++
					} else if tok.Value == ")" {
						parenDepth--
					}

					if parenDepth == 0 && tok.Value == ";" {
						ruleMatched = false
						lastErr = fmt.Errorf("hit semicolon before block start")
						break
					}

					if hasRecover && parenDepth == 0 {
						isSync := false
						for _, recRule := range recoverRules {
							for _, syncTok := range recRule.Sequence {
								if tok.Value == syncTok.Target {
									isSync = true
									break
								}
							}
						}
						if isSync {
							ruleMatched = false
							lastErr = fmt.Errorf("hit recover sync point %s before block start", tok.Value)
							break
						}
					}

					sig += tok.Value + " "
					lex.Next()
				}

				if !ruleMatched {
					break
				}
				currentNode.Metadata["Signature"] = strings.TrimSpace(sig)
			} else if step.Target == "BLOCK_START" {
				tok := lex.Next()
				if tok.Value != "BLOCK_START" {
					ruleMatched = false
					lastErr = fmt.Errorf("expected BLOCK_START, got %s", tok.Value)
					break
				}
				if bodyDoc {
					if doc := lex.Peek(); doc.Type == scanner.String {
						currentNode.CommentStartLine = doc.StartLine
						currentNode.CommentEndLine = doc.Line
						lex.Next()
					}
				}
				var blockEdges []*model.Edge
				var blockNodes []*model.Node
				var err error
				blockEdges, blockNodes, endLine, err = e.parseBlockEdges(currentNode, lex, rules)
				if err != nil {
					ruleMatched = false
					lastErr = err
					break
				}
				edges = append(edges, blockEdges...)
				nestedNodes = append(nestedNodes, blockNodes...)
			} else {
				tok := lex.Next()
				if tok.Value != step.Target {
					ruleMatched = false
					lastErr = fmt.Errorf("expected %s, got %s", step.Target, tok.Value)
					break
				}
				if step.Capture != "" {
					captures[step.Capture] = tok.Value
					if step.Capture == "Name" {
						currentNode.Name = tok.Value
					} else if step.Capture == "ReceiverType" {
						currentNode.Scope = tok.Value
					}
				}
			}
		}

		if ruleMatched {
			if endLine == 0 {
				endLine = lex.Line()
			}
			currentNode.EndLine = endLine
			return append([]*model.Node{currentNode}, nestedNodes...), edges, nil
		}
	}

	lex.SetPosition(startPos)
	return nil, nil, lastErr
}

// reservedWords is the set of the grammar's ReservedWords: keywords and
// constructors that look like a call target before "(" but never are one.
func reservedWords(rules map[string][]*Rule) map[string]bool {
	set := make(map[string]bool)
	for _, rule := range rules["ReservedWords"] {
		for _, step := range rule.Sequence {
			set[step.Target] = true
		}
	}
	return set
}

// ruleDeclaresBodyDoc reports whether the rule says its documentation is the
// first string of its body (`Doc:body`, a Python docstring) instead of the
// comment above it.
func ruleDeclaresBodyDoc(rule *Rule) bool {
	for _, step := range rule.Sequence {
		if step.Capture == "Doc" {
			return step.Target == "body"
		}
	}
	return false
}

// parseBlockEdges reads the body of parent, the lexer standing just past its
// opening BLOCK_START, up to the matching BLOCK_END. It adds the variables (and
// for a type the fields) to parent.Children, the interface methods to its
// metadata, and returns the call edges, the methods nested in a type and the
// line the body ends on. A Recover sync token at column 1 aborts the body: the
// braces are unbalanced and the token starts the next declaration.
func (e *Engine) parseBlockEdges(parent *model.Node, lex *Lexer, rules map[string][]*Rule) ([]*model.Edge, []*model.Node, int, error) {
	var edges []*model.Edge
	var nestedNodes []*model.Node
	depth := 1
	recoverRules, hasRecover := rules["Recover"]
	var endLine int

	innerVars := rules["InnerVar"]
	innerCalls := rules["InnerCall"]
	innerFields := rules["InnerField"]
	interfaceMethods := rules["InterfaceMethod"]
	_, hasMethod := rules["Method"]
	reserved := reservedWords(rules)
	var interfaceMethodNames []string

	for depth > 0 {
		t := lex.Next()
		endLine = t.Line
		if t.Type == scanner.EOF {
			return nil, nil, endLine, fmt.Errorf("unexpected EOF in block")
		}

		if hasRecover && t.Column == 1 {
			for _, recRule := range recoverRules {
				for _, syncTok := range recRule.Sequence {
					if t.Value == syncTok.Target && !startsInnerVar(innerVars, t.Value) {
						lex.SetPosition(lex.Position() - 1)
						return nil, nil, endLine, fmt.Errorf("aborting block: found sync token %s at column 1", t.Value)
					}
				}
			}
		}

		if t.Value == "BLOCK_START" {
			depth++
		} else if t.Value == "BLOCK_END" {
			depth--
		} else {
			pos := lex.Position()
			lex.SetPosition(pos - 1)
			lineNum := lex.Line()

			matched := false

			if parent.Type == "type" && hasMethod {
				if methodNodes, methodEdges, err := e.matchRule(lex, rules, "Method"); err == nil && methodNodes != nil {
					methodNodes[0].Scope = parent.Name
					nestedNodes = append(nestedNodes, methodNodes...)
					edges = append(edges, methodEdges...)
					matched = true
				} else {
					lex.SetPosition(pos - 1)
				}
			}

			if !matched && parent.Type == "interface" {
				if captures, isMethod := e.matchInnerRule(lex, interfaceMethods); isMethod {
					interfaceMethodNames = append(interfaceMethodNames, captures["Name"])
					matched = true
				} else {
					lex.SetPosition(pos - 1)
				}
			}

			if !matched && parent.Type != "interface" {
				if captures, isVar := e.matchInnerRule(lex, innerVars); isVar {
					parent.Children = append(parent.Children, &model.Node{
						Type:  "variable",
						Name:  captures["Name"],
						Scope: parent.Name,
						Line:  lineNum,
					})
					matched = true
				} else {
					lex.SetPosition(pos - 1)
					if captures, isCall := e.matchInnerRule(lex, innerCalls); isCall {
						if !reserved[captures["Target"]] {
							edges = append(edges, &model.Edge{
								Source:    parent.Name,
								Target:    captures["Target"],
								Type:      "calls",
								Qualifier: captures["Qualifier"],
							})
						}
						matched = true
					} else {
						lex.SetPosition(pos - 1)
						if parent.Type == "type" && lex.FirstOnLine() {
							if captures, isField := e.matchInnerRule(lex, innerFields); isField {
								fieldNode := &model.Node{
									Type:     "field",
									Name:     captures["Name"],
									Scope:    parent.Name,
									Line:     lineNum,
									Metadata: make(map[string]string),
								}
								fieldNode.Metadata["Type"] = captures["Type"]
								parent.Children = append(parent.Children, fieldNode)
								matched = true
							}
						}
					}
				}
			}

			if !matched {
				lex.SetPosition(pos)
			}
		}
	}
	if len(interfaceMethodNames) > 0 {
		parent.Metadata["InterfaceMethods"] = strings.Join(interfaceMethodNames, ",")
	}
	return edges, nestedNodes, endLine, nil
}

// matchInnerRule tries the fixed-length alternatives of an inner rule at the
// lexer's position. The first that matches and captures something wins: it
// consumes exactly the tokens of its sequence and returns the captured values.
// Otherwise the lexer is back where it started.
func (e *Engine) matchInnerRule(lex *Lexer, ruleGroup []*Rule) (map[string]string, bool) {
	if len(ruleGroup) == 0 {
		return nil, false
	}

	startPos := lex.Position()

	for _, rule := range ruleGroup {
		lex.SetPosition(startPos)
		matched := true
		captures := make(map[string]string)

		for _, step := range rule.Sequence {
			tok := lex.Next()

			if step.Target == "Ident" {
				if tok.Type != scanner.Ident {
					matched = false
					break
				}
				if step.Capture != "" {
					captures[step.Capture] = tok.Value
				}
			} else if step.Target == "String" {
				if tok.Type != scanner.String {
					matched = false
					break
				}
				if step.Capture != "" {
					captures[step.Capture] = stripQuotes(tok.Value)
				}
			} else {
				// literal match
				if tok.Value != step.Target {
					matched = false
					break
				}
			}
		}

		if matched && len(captures) > 0 {
			return captures, true
		}
	}

	lex.SetPosition(startPos)
	return nil, false
}

// recoverIsland skips what no top-level rule matched: at least one token, then
// up to the next Recover sync token, so parsing always makes progress.
func (e *Engine) recoverIsland(lex *Lexer, rules map[string][]*Rule) {
	recoverRules, ok := rules["Recover"]
	if !ok || len(recoverRules) == 0 {
		lex.Next()
		return
	}

	// Always consume at least one token to guarantee progress
	lex.Next()

	for {
		tok := lex.Peek()
		if tok.Type == scanner.EOF {
			break
		}

		isSync := false
		for _, recRule := range recoverRules {
			for _, syncTok := range recRule.Sequence {
				if tok.Value == syncTok.Target {
					isSync = true
					break
				}
			}
		}

		if isSync {
			break
		}
		lex.Next()
	}
}

// startsInnerVar reports whether value is the leading literal of an
// InnerVar rule, i.e. a keyword (const, let, var, int, ...) that is a
// legal statement start inside a body. Such a token at column 1 is
// ambiguous with a top-level declaration start, so it must not trigger
// the column-1 sync abort: flush-left bodies would otherwise vanish.
func startsInnerVar(innerVars []*Rule, value string) bool {
	for _, r := range innerVars {
		if len(r.Sequence) > 0 && r.Sequence[0].Capture == "" && r.Sequence[0].Target == value {
			return true
		}
	}
	return false
}
