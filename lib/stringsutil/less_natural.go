package stringsutil

import (
	"math"
	"strings"
)

// LessNatural returns true if a is less than b using natural sort comparison.
//
// See https://en.wikipedia.org/wiki/Natural_sort_order
func LessNatural(a, b string) bool {
	for {
		// Skip common prefix except of decimal digits
		n := min(len(a), len(b))
		i := 0
		for i < n {
			cA := a[i]
			cB := b[i]
			if cA == cB {
				if digitValue(cA) <= 9 {
					break
				}
				i++
				continue
			}
			if digitValue(cA) <= 9 {
				if digitValue(cB) <= 9 {
					break
				}
				return true
			}
			if digitValue(cB) <= 9 {
				return false
			}
			// This should work properly for utf8 bytes in the middle of encoded unicode char, since:
			// - utf8 bytes for multi-byte chars are bigger than decimal digit chars
			// - sorting of utf8-encoded strings works properly thanks to utf8 properties
			return cA < cB
		}
		a = a[i:]
		b = b[i:]
		if len(a) == 0 || len(b) == 0 {
			return len(a) < len(b)
		}

		// Collect digit prefixes for a and b and then compare them.
		iA, nA, okA := parseDigits(a)
		iB, nB, okB := parseDigits(b)
		if !okA || !okB {
			var c int
			c, iA, iB = compareDigits(a, b)
			if c != 0 {
				return c < 0
			}
		} else if nA != nB {
			return nA < nB
		}
		if iA != iB {
			return iA < iB
		}
		a = a[iA:]
		b = b[iB:]
	}
}

func parseDigits(s string) (int, uint64, bool) {
	i, n := 1, uint64(digitValue(s[0]))
	for ; i < len(s); i++ {
		d := digitValue(s[i])
		if d > 9 {
			break
		}
		if n > (math.MaxUint64-9)/10 {
			return 0, 0, false
		}
		n = n*10 + uint64(d)
	}
	return i, n, true
}

func digitValue(c byte) byte {
	return c - '0'
}

func digitsLen(s string) int {
	i := 0
	for i < len(s) && digitValue(s[i]) <= 9 {
		i++
	}
	return i
}

func compareDigits(a, b string) (int, int, int) {
	iA := digitsLen(a)
	iB := digitsLen(b)
	nA := strings.TrimLeft(a[:iA], "0")
	nB := strings.TrimLeft(b[:iB], "0")
	if len(nA) != len(nB) {
		return len(nA) - len(nB), iA, iB
	}
	return strings.Compare(nA, nB), iA, iB
}
