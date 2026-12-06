package tsfront

import (
	"reflect"
	"testing"
)

func TestParseReplaceTemplate(t *testing.T) {
	cases := []struct {
		in     string
		groups int
		want   []replacePart
		ok     bool
	}{
		{`\$&`, 0, []replacePart{{text: `\`, group: -1}, {group: 0}}, true},
		{`$1`, 1, []replacePart{{group: 1}}, true},
		{`a$$b`, 0, []replacePart{{text: `a$b`, group: -1}}, true},
		{`$2`, 1, []replacePart{{text: `$2`, group: -1}}, true},
		{`$0x`, 1, []replacePart{{text: `$0x`, group: -1}}, true},
		{`x$`, 0, []replacePart{{text: `x$`, group: -1}}, true},
		{`$z`, 0, []replacePart{{text: `$z`, group: -1}}, true},
		{"$`", 0, nil, false},
		{`$'`, 0, nil, false},
		{`$<n>`, 0, nil, false},
		{`$12`, 12, nil, false},
	}
	for _, c := range cases {
		got, ok := parseReplaceTemplate(c.in, c.groups)
		if ok != c.ok || ok && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: got %v %v, want %v %v", c.in, got, ok, c.want, c.ok)
		}
	}
	for pattern, want := range map[string]int{`\\(['\\])`: 1, `(a)(?:b)[(]`: 1, `[.*+?^${}()|[\]\\]`: 0, `\(x\)`: 0} {
		if got := regexGroupCount(pattern); got != want {
			t.Errorf("groups %q = %d, want %d", pattern, got, want)
		}
	}
}
