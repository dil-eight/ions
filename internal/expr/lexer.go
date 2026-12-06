package expr

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"
)

// Error is a mistake in an expression, found while reading or evaluating it.
type Error struct {
	// Pos is the byte offset in the expression the mistake is at.
	Pos int
	Msg string
	// Expr is the expression, or the whole string it stands in when only
	// that is known. It may be empty.
	Expr string
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s. Located at position %d within expression", e.Msg, e.Pos+1)
	if e.Expr != "" {
		s += ": " + e.Expr
	}
	return s
}

func errorAt(pos int, format string, args ...any) *Error {
	return &Error{Pos: pos, Msg: fmt.Sprintf(format, args...)}
}

type tokenKind int

const (
	tkEOF tokenKind = iota
	tkNull
	tkBool
	tkNumber
	tkString
	tkIdent // a named value, a property name or a function name
	tkLParen
	tkRParen
	tkLBracket
	tkRBracket
	tkComma
	tkDot
	tkStar
	tkNot
	tkOp // == != < <= > >= && ||
)

type token struct {
	kind  tokenKind
	pos   int
	text  string
	value Value // of a literal
}

// endsValue reports whether a value can end with this token, which decides
// whether a following "." reads a property or starts a number.
func (t token) endsValue() bool {
	switch t.kind {
	case tkNull, tkBool, tkNumber, tkString, tkIdent, tkRParen, tkRBracket, tkStar:
		return true
	}
	return false
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || isDigit(c) || c == '-'
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

// lex splits an expression into tokens, ending with tkEOF.
func lex(src string) ([]token, error) {
	var toks []token
	add := func(kind tokenKind, pos int, text string, value Value) {
		toks = append(toks, token{kind: kind, pos: pos, text: text, value: value})
	}
	prev := func() token {
		if len(toks) == 0 {
			return token{}
		}
		return toks[len(toks)-1]
	}

	for i := 0; i < len(src); {
		c := src[i]
		next := byte(0)
		if i+1 < len(src) {
			next = src[i+1]
		}
		switch {
		case isSpace(c):
			i++
		case c == '(':
			add(tkLParen, i, "(", nil)
			i++
		case c == ')':
			add(tkRParen, i, ")", nil)
			i++
		case c == '[':
			add(tkLBracket, i, "[", nil)
			i++
		case c == ']':
			add(tkRBracket, i, "]", nil)
			i++
		case c == ',':
			add(tkComma, i, ",", nil)
			i++
		case c == '*':
			add(tkStar, i, "*", nil)
			i++
		case c == '!':
			if next == '=' {
				add(tkOp, i, "!=", nil)
				i += 2
			} else {
				add(tkNot, i, "!", nil)
				i++
			}
		case c == '<' || c == '>':
			if next == '=' {
				add(tkOp, i, src[i:i+2], nil)
				i += 2
			} else {
				add(tkOp, i, src[i:i+1], nil)
				i++
			}
		case (c == '=' || c == '&' || c == '|') && next == c:
			add(tkOp, i, src[i:i+2], nil)
			i += 2
		case c == '\'':
			text, end, err := lexString(src, i)
			if err != nil {
				return nil, err
			}
			add(tkString, i, src[i:end], text)
			i = end
		case c == '.' && (prev().endsValue() || !isDigit(next)):
			add(tkDot, i, ".", nil)
			i++
		case c == '.' || c == '-' || c == '+' || isDigit(c):
			end := i + 1
			for end < len(src) && !isSpace(src[end]) && !strings.ContainsRune("()[],!<>=&|'*", rune(src[end])) {
				end++
			}
			text := src[i:end]
			f := parseNumber(text)
			if math.IsNaN(f) {
				return nil, errorAt(i, "Unexpected symbol: '%s'", text)
			}
			add(tkNumber, i, text, f)
			i = end
		case isIdentStart(c):
			end := i + 1
			for end < len(src) && isIdentPart(src[end]) {
				end++
			}
			text := src[i:end]
			// After a "." every word is a property name, keywords too.
			switch {
			case prev().kind == tkDot:
				add(tkIdent, i, text, nil)
			case text == "null":
				add(tkNull, i, text, nil)
			case text == "true":
				add(tkBool, i, text, true)
			case text == "false":
				add(tkBool, i, text, false)
			case text == "NaN":
				add(tkNumber, i, text, math.NaN())
			case text == "Infinity":
				add(tkNumber, i, text, math.Inf(1))
			default:
				add(tkIdent, i, text, nil)
			}
			i = end
		default:
			r, _ := utf8.DecodeRuneInString(src[i:])
			return nil, errorAt(i, "Unexpected symbol: '%c'", r)
		}
	}
	add(tkEOF, len(src), "", nil)
	return toks, nil
}

// lexString reads a string in single quotes that starts at src[start]; two
// quotes in a row stand for one. It returns the text and the offset after
// the closing quote.
func lexString(src string, start int) (string, int, error) {
	var b strings.Builder
	for i := start + 1; i < len(src); i++ {
		if src[i] != '\'' {
			b.WriteByte(src[i])
			continue
		}
		if i+1 < len(src) && src[i+1] == '\'' {
			b.WriteByte('\'')
			i++
			continue
		}
		return b.String(), i + 1, nil
	}
	return "", 0, errorAt(start, "The string is not closed: %s", src[start:])
}
