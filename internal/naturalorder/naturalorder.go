// Package naturalorder compares names the way people number them.
package naturalorder

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Compare orders strings the way ABS's naturalSort does (an Intl.Collator with
// numeric collation and base sensitivity): letters compare without case, and
// runs of digits compare by value.
func Compare(a, b string) int {
	for a != "" && b != "" {
		ca, sizeA := utf8.DecodeRuneInString(a)
		cb, sizeB := utf8.DecodeRuneInString(b)
		digitA, digitB := unicode.IsDigit(ca), unicode.IsDigit(cb)
		if digitA && digitB {
			var na, nb string
			na, a = cutDigits(a)
			nb, b = cutDigits(b)
			if len(na) != len(nb) {
				return len(na) - len(nb)
			}
			if c := strings.Compare(na, nb); c != 0 {
				return c
			}
			continue
		}
		// Every digit sorts against other characters as "0" does. With its own
		// code point, "100" < "b" < "\u0663" < "100" would have no order.
		if digitA {
			ca = '0'
		}
		if digitB {
			cb = '0'
		}
		if ca, cb = unicode.ToLower(ca), unicode.ToLower(cb); ca != cb {
			return int(ca - cb)
		}
		a, b = a[sizeA:], b[sizeB:]
	}
	return len(a) - len(b)
}

// cutDigits splits the leading run of digits off s, without its zeros.
func cutDigits(s string) (digits, rest string) {
	end := strings.IndexFunc(s, func(r rune) bool { return !unicode.IsDigit(r) })
	if end < 0 {
		end = len(s)
	}
	return strings.TrimLeft(s[:end], "0"), s[end:]
}
