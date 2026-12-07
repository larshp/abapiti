package tsfront

import "testing"

// Upstream SuperConstructorCall adds IMethodDefinition values to a
// Set<Identifier>: the interface extends Identifier, which has private
// members, so every implementation is an Identifier.
func TestInterfaceExtendingNominalClassUpcasts(t *testing.T) {
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": `export class Identifier {
  private readonly name: string;
  public constructor(name: string) { this.name = name; }
  public getName(): string { return this.name; }
}
export interface IMethod extends Identifier { isStatic(): boolean; }
export class Method extends Identifier implements IMethod {
  public isStatic(): boolean { return false; }
}
export class Probe {
  static run(): string {
    const ret = new Set<Identifier>();
    const methods: IMethod[] = [new Method("a"), new Method("b")];
    ret.add(new Identifier("x"));
    for (const m of methods) {
      ret.add(m);
    }
    const all: Identifier[] = [];
    all.push(methods[0]);
    return Array.from(ret).map(i => i.getName()).join(",") + "/" + all.length;
  }
}`}, []string{"input.ts"})
	if got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())"); got != "x,a,b/1" {
		t.Fatalf("Go %q", got)
	}
}
