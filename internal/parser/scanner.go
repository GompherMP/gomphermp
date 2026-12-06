package parser

import (
	"fmt"
	"strings"
)

// This file holds the low-level scanner used by the clause parser. Everything
// here operates on raw directive text (the part after "//gompher <kind>") and
// never on Go source, so it only has to understand parentheses, quotes and
// common bracket pairs.

// readWord returns the leading identifier (letters, digits, underscore) of s
// and the remaining text. Leading whitespace is skipped.
func readWord(s string) (word, rest string) {
	s = strings.TrimLeft(s, " \t")
	i := 0
	for i < len(s) && isWordByte(s[i]) {
		i++
	}
	return s[:i], s[i:]
}

func isWordByte(b byte) bool {
	return b == '_' ||
		(b >= 'a' && b <= 'z') ||
		(b >= 'A' && b <= 'Z') ||
		(b >= '0' && b <= '9')
}

// readParenBody expects s to start with '(' (after optional whitespace) and
// returns the balanced contents, plus everything after the matching ')'.
// Nested parentheses, string literals and rune literals are skipped correctly.
func readParenBody(clause, s string) (body, rest string, err error) {
	s = strings.TrimLeft(s, " \t")
	if !strings.HasPrefix(s, "(") {
		return "", "", fmt.Errorf("clause %q requires parentheses, e.g. %s(...)", clause, clause)
	}

	end, ok := matchingParen(s, 0)
	if !ok {
		return "", "", fmt.Errorf("clause %q has unbalanced parentheses", clause)
	}
	return s[1:end], s[end+1:], nil
}

// matchingParen returns the index of the ')' that closes the '(' at start.
func matchingParen(s string, start int) (int, bool) {
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			next, ok := skipQuoted(s, i)
			if !ok {
				return 0, false
			}
			i = next
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

// skipQuoted returns the index of the closing quote for the literal starting
// at i, honouring backslash escapes in interpreted strings and runes.
func skipQuoted(s string, i int) (int, bool) {
	quote := s[i]
	if quote == '`' {
		for j := i + 1; j < len(s); j++ {
			if s[j] == '`' {
				return j, true
			}
		}
		return 0, false
	}
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++ // skip the escaped byte
		case quote:
			return j, true
		}
	}
	return 0, false
}

// splitTopLevel splits s on sep, ignoring separators nested inside parentheses,
// brackets, braces or string/rune literals.
func splitTopLevel(s string, sep byte) []string {
	var parts []string
	depth := 0
	last := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			next, ok := skipQuoted(s, i)
			if !ok {
				// Unterminated literal: treat the rest as literal text.
				parts = append(parts, s[last:])
				return parts
			}
			i = next
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case sep:
			if depth == 0 {
				parts = append(parts, s[last:i])
				last = i + 1
			}
		}
	}
	parts = append(parts, s[last:])
	return parts
}

// topLevelIndex returns the index of the first sep at nesting depth zero,
// or -1 when absent.
func topLevelIndex(s string, sep byte) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			next, ok := skipQuoted(s, i)
			if !ok {
				return -1
			}
			i = next
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case sep:
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// snippet shortens text for use in an error message.
func snippet(text string) string {
	const max = 40
	text = strings.TrimSpace(text)
	if len(text) <= max {
		return text
	}
	return text[:max] + "..."
}
