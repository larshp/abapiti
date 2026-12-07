package tsfront

import "testing"

// Upstream Select passes `code => this.findFieldType(...)` from a static
// method: there `this` is the class, and the closure needs no receiver.
func TestStaticThisClosureCallsStaticMember(t *testing.T) {
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": `export class Probe {
  private static base = 10;
  private static twice(n: number): number { return n * 2; }
  private static apply(f: (n: number) => number): number { return f(3); }
  public static run(): string {
    const direct = this.twice(1);
    return direct + ":" + Probe.apply(n => this.twice(n) + this.base);
  }
}`}, []string{"input.ts"})
	if got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())"); got != "2:16" {
		t.Fatalf("Go %q, want 2:16", got)
	}
}
