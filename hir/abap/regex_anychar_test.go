package abap

import "testing"

// [\s\S] is "any code unit" and maps to FIND REGEX's dotall `.`; other
// class complements stay refused on the POSIX path.
func TestPOSIXAnyCharClass(t *testing.T) {
	for in, want := range map[string]string{
		`^'([\s\S]*)'$`: `^'(.*)'$`,
		`a[\S\s]b`:      `a.b`,
		`\[\s\S]`:       `\[` + "[" + jsWhitespaceMembers + "][^" + jsWhitespaceMembers + "]]",
	} {
		if got, _ := regexPattern(in, "g"); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]bool{`^'([\s\S]*)'$`: false, `[\S\s]`: false, `[a\S]`: true, `x[\s\S][^\S]`: true, `\[\s\S]`: false} {
		if got := regexHasClassComplement(in); got != want {
			t.Errorf("complement %s = %v, want %v", in, got, want)
		}
	}
}
