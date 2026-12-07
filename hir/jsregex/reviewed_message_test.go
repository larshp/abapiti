package jsregex

import (
	"regexp"
	"testing"
)

// Expected values recorded from Node's RegExp.prototype.test.
func TestReviewedMessageLiterals(t *testing.T) {
	inputs := []string{"''", "'a'", "'it''s'", "'a'b'", "'\n'", "'", "'a''", "x'a'", "'a'x", "``", "`a``b`", "`a`b`", "`\n`"}
	for key, want := range map[string][]bool{
		"^'([^']|'')*'$/": {true, true, true, false, true, false, false, false, false, false, false, false, false},
		"^`([^`]|``)*`$/": {false, false, false, false, false, false, false, false, false, true, true, false, true},
	} {
		spec, ok := Reviewed[key]
		if !ok {
			t.Fatalf("%s not reviewed", key)
		}
		re := regexp.MustCompile(spec[0])
		for i, in := range inputs {
			if got := re.MatchString(in); got != want[i] {
				t.Errorf("%s on %q: got %v, Node %v", key, in, got, want[i])
			}
		}
	}
}
