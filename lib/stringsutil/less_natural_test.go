package stringsutil

import (
	"strings"
	"testing"
)

func TestLessNatural(t *testing.T) {
	f := func(a, b string, resultExpected bool) {
		t.Helper()

		result := LessNatural(a, b)
		if result != resultExpected {
			t.Fatalf("unexpected result for LessNatural(%q, %q); got %v; want %v", a, b, result, resultExpected)
		}
	}

	// comparison with empty string
	f("", "", false)
	f("", "foo", true)
	f("foo", "", false)
	f("", "123", true)
	f("123", "", false)

	// identical values
	f("foo", "foo", false)
	f("123", "123", false)
	f("foo123", "foo123", false)
	f("123foo", "123foo", false)
	f("000", "000", false)
	f("00123", "00123", false)
	f("00foo", "00foo", false)
	f("abc00foo0123", "abc00foo0123", false)

	// identical values with different number of zeroes in front of them
	f("00123", "0123", false)
	f("0123", "00123", true)

	// numeric comparison
	f("123", "99", false)
	f("99", "123", true)

	// negative numbers (works unexpectedly - this is OK for natural sort order)
	f("-93", "5", false)
	f("5", "-93", true)
	f("-9", "-5", false)
	f("-5", "-9", true)
	f("-93", "foo", true)
	f("foo", "-93", false)
	f("foo-9", "foo-10", true)
	f("foo-10", "foo-9", false)

	// floating-point comparison (works unexpectedly - this is OK for natural sort order)
	f("1.23", "1.123", true)
	f("1.123", "1.23", false)

	// non-numeric comparison
	f("foo", "bar", false)
	f("fo", "bar", false)
	f("bar", "foo", true)
	f("bar", "fo", true)

	// comparison with common non-numeric prefix
	f("abc_foo", "abc_bar", false)
	f("abc_bar", "abc_foo", true)
	f("abc_foo", "abc_", false)
	f("abc_", "abc_foo", true)
	f("abc_123", "abc_foo", true)
	f("abc_foo", "abc_123", false)

	// comparison with common numeric prefix
	f("123foo", "123bar", false)
	f("123bar", "123foo", true)
	f("123", "123bar", true)
	f("123bar", "123", false)
	f("123_456", "123_78", false)
	f("123_78", "123_456", true)

	// too big integers
	f("1234567890123456789012345", "1234567890123456789012345", false)
	f("1234567890123456789012345", "123456789012345678901234", false)
	f("123456789012345678901234", "1234567890123456789012345", true)
	f("193456789012345678901234", "1234567890123456789012345", true)
	f("1234567890123456789012345", "193456789012345678901234", false)
	f("1934", "1234567890123456789012345", true)
	f("1234567890123456789012345", "1934", false)
	f("1234567890123456789012345foo", "1234567890123456789012345bar", false)
	f("1234567890123456789012345bar", "1234567890123456789012345foo", true)
	f("01234567890123456789012345", "1234567890123456789012345", false)
	f("1234567890123456789012345", "01234567890123456789012345", true)

	// too big integers with many zeroes after the first digit
	f("1"+strings.Repeat("0", 64), "9"+strings.Repeat("0", 63), false)
	f("9"+strings.Repeat("0", 63), "1"+strings.Repeat("0", 64), true)
	f("1"+strings.Repeat("0", 64)+"1", "1"+strings.Repeat("0", 64)+"2", true)
	f("1"+strings.Repeat("0", 64)+"2", "1"+strings.Repeat("0", 64)+"1", false)
	f("18446744073709551616", "18446744073709551615", false)
	f("18446744073709551615", "18446744073709551616", true)

	// too big integers with equal numeric prefix and distinct endings
	n := "1234567890123456789012345678901234567890"
	f(n+"2a", n+"1", false)
	f(n+"1", n+"2a", true)
	f(n+"9", n+"10", true)
	f(n+"10", n+"9", false)
	f(n, n+"a", true)
	f(n+"a", n, false)
	f(n+"a", n+"0", true)
	f(n+"0", n+"a", false)
	f(n+"a9", n+"a10", true)
	f(n+"a10", n+"a9", false)
	f(n+"a"+n+"9", n+"a"+n+"10", true)
	f(n+"a"+n+"10", n+"a"+n+"9", false)

	// too big integers in values with common prefix
	f("0000000000000000a0ffa34e", "00000000000000005b", true)
	f("00000000000000005b", "0000000000000000720224738220647340906ec4", true)
	f("0000000000000000a0ffa34e", "0000000000000000720224738220647340906ec4", true)
	f("0000000000000000720224738220647340906ec4", "0000000000000000a0ffa34e", false)

	// integers with many zeroes in front
	f("00000000000000000000000000123", "0000000000000000000000000045", false)
	f("0000000000000000000000000045", "00000000000000000000000000123", true)

	// unicode strings
	f("бвг", "мирг", true)
	f("мирг", "бвг", false)
	f("abcde", "мирг", true)
	f("мирг", "abcde", false)
	f("123", "мирг", true)
	f("мирг", "123", false)
	f("12345", "мирг", true)
	f("мирг", "12345", false)
}
