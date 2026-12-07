package tsfront

import "testing"

// Upstream findAttributeOwner tests `getAll().includes(found as ClassAttribute)`
// and `getConstants().includes(found as ClassConstant)` for sibling classes:
// a value of the other class is just absent.
func TestIncludesSiblingCastMatchesNode(t *testing.T) {
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": `export class Base { public n = 1; }
export class A extends Base { public a = 1; }
export class C extends Base { public c = 1; }
export class Probe {
  public static owner(as: A[], cs: C[], found: A | C): string {
    if (as.includes(found as A)) {
      return "a";
    }
    if (cs.includes(found as C)) {
      return "c";
    }
    return "-";
  }
  public static run(): string {
    const a = new A();
    const c = new C();
    return Probe.owner([a], [c], a) + Probe.owner([a], [c], c) + Probe.owner([a], [], c) + Probe.owner([], [c], new A());
  }
}`}, []string{"input.ts"})
	if got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())"); got != "ac--" {
		t.Fatalf("Go %q, want ac--", got)
	}
}
