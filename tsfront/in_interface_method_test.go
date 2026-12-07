package tsfront

import "testing"

// Upstream SuperConstructorCall tests `"getSuperClass" in current` where both
// IClassDefinition and IInterfaceDefinition declare getSuperClass.
func TestInRequiredInterfaceMethodIsPresent(t *testing.T) {
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": `export interface IShape { name(): string; parent(): string | undefined; }
export class Circle implements IShape { name() { return "circle"; } parent() { return "shape"; } }
export class Root implements IShape { name() { return "root"; } parent(): undefined { return undefined; } }
export class Probe {
  static walk(s: IShape): string {
    if ("parent" in s) {
      return s.name() + ">" + (s.parent() ?? "-");
    }
    return s.name();
  }
  static run(): string { return Probe.walk(new Circle()) + "," + Probe.walk(new Root()); }
}`}, []string{"input.ts"})
	if got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())"); got != "circle>shape,root>-" {
		t.Fatalf("Go %q", got)
	}
	// A name the interface does not require may or may not be present.
	requireDiagnostic(t, sourceProbe(t, `export interface I { a(): number; }
export class P { static f(x: I): boolean { return "b" in x; } }`), "unsupported-expr")
}
