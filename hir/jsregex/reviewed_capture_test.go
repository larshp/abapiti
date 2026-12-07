package jsregex

import (
	"encoding/json"
	"math/rand"
	"os/exec"
	"regexp"
	"testing"
	"unicode/utf16"
)

// Patterns reviewed for the 2.120.136 pin whose callers read capture groups
// or match indices: compare the first exec result (index and every group)
// with Node, including the whole-input exclusion.
func TestReviewedCapturesNodeOracle(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("Node absent")
	}
	cases := map[string][]string{
		"^(['`]?)(\\d+)\\1$/":                     {"", "1", "123", "'12'", "`12`", "'12`", "`12'", "'12", "12'", "`12", "12`", "''", "'a'", "1 2", "'1'2'", "١"},
		`^'([\s\S]*)'$/`:                          {"''", "'a'", "'a\nb'", "'it\\'s'", "'a'b'", "a'", "'", "' '"},
		`[.*+?^${}()|[\]\\]/g`:                    {"abc", "a.b", "x[y]", "\\", "^$", "{}()|", "?+*"},
		`<\/?([a-zA-Z][\w-]*)(\s[^<>]*)?\/?>/g`:   {"<p>", "</p>", "<br/>", "<br />", "<a href=\"x\">", "<a\thref=x/>", "<1>", "< p>", "<p-x_1 y>", "text <em>x</em>", "<a/b>", "<a b>"},
		`^@(parameter|raising|exception)(\s|$)/i`: {"@parameter", "@PARAMETER x", "@raising\tx", "@exceptionx", "@Exception", "@param", " @raising", "@raising ", "@raſsing"},
		`<p\s[^>]*class\s*=\s*"shorttext(?:\s+synchronized)?"[^>]*>([\s\S]*?)<\/p>/gi`: {
			`<p class="shorttext">abc</p>`, `<P CLASS = "ShortText Synchronized">a</p>b</p>`, `<p class="shorttext">x\ny</P>`,
			`<p id="1" class="shorttext synchronized" lang="en">t</p>`, `<p class="shorttextx">t</p>`, `<pclass="shorttext">t</p>`, `<p class="shorttext"></p>`},
		`\n/g`:                                  {"a\nb", "ab", "\r\n"},
		`\r$/`:                                  {"a\r", "a\r\n", "\r", "a"},
		`^(.+?)\s+IS\s+(?:NOT\s+)?INITIAL\s*$/`: {"LT_TAB IS INITIAL", "LT_TAB IS NOT INITIAL", "A IS B IS INITIAL", "X  IS   NOT   INITIAL  ", "IS INITIAL", " IS INITIAL", "A IS INITIALX", "A\nB IS INITIAL", "A IS NOT  INITIAL"},
	}
	alphabet := []rune("ab1'`\\ \t\n<>/=\"pPIS@-_.é ")
	rng := rand.New(rand.NewSource(2120136))
	type probe struct{ Pattern, Input string }
	var probes []probe
	for pattern, inputs := range cases {
		for _, in := range inputs {
			probes = append(probes, probe{pattern, in})
		}
		for i := 0; i < 200; i++ {
			var s []rune
			for j, n := 0, rng.Intn(14); j < n; j++ {
				s = append(s, alphabet[rng.Intn(len(alphabet))])
			}
			probes = append(probes, probe{pattern, string(s)})
		}
	}
	data, _ := json.Marshal(probes)
	script := `const ps=JSON.parse(require("fs").readFileSync(0,"utf8"));process.stdout.write(JSON.stringify(ps.map(({Pattern:p,Input:s})=>{const i=p.lastIndexOf("/");const m=new RegExp(p.slice(0,i),p.slice(i+1)).exec(s);return m===null?null:[m.index,...Array.from(m,g=>g===undefined?null:g)]})))`
	cmd := exec.Command("node", "-e", script)
	stdin, _ := cmd.StdinPipe()
	go func() { stdin.Write(data); stdin.Close() }()
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var want []*[]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	for i, p := range probes {
		spec, ok := Reviewed[p.Pattern]
		if !ok {
			t.Fatalf("%s not reviewed", p.Pattern)
		}
		var got *[]any
		if spec[1] == "" || !regexp.MustCompile(spec[1]).MatchString(p.Input) {
			if m := regexp.MustCompile(spec[0]).FindStringSubmatchIndex(p.Input); m != nil {
				row := []any{float64(len(utf16.Encode([]rune(p.Input[:m[0]]))))}
				for g := 0; g < len(m); g += 2 {
					if m[g] < 0 {
						row = append(row, nil)
					} else {
						row = append(row, p.Input[m[g]:m[g+1]])
					}
				}
				got = &row
			}
		}
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(want[i])
		if string(gj) != string(wj) {
			t.Errorf("/%s on %q: Go %s, Node %s", p.Pattern, p.Input, gj, wj)
		}
	}
	t.Logf("%d probes equal to Node", len(probes))
}
