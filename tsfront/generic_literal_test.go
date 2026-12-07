package tsfront

import "testing"

// Upstream matchParameters<T> receives `fields.map(f => ({node: f, name: ...}))`
// and returns SuppliedParameter<T> rows read back as T = ExpressionNode.
func TestGenericParenthesizedLiteralRows(t *testing.T) {
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": `export class Node { public constructor(public readonly text: string) {} }
export type Supplied<T> = {node: T, name: string, declared: string | undefined};
export function match<T>(declared: readonly string[], supplied: readonly {node: T, name: string}[]): Supplied<T>[] {
  return supplied.map(s => ({...s, declared: declared.find(d => d === s.name)}));
}
export class Probe {
  static check(rows: Supplied<Node>[]): string {
    return rows.map(r => r.node.text + "=" + (r.declared ?? "?")).join(",");
  }
  static run(): string {
    const fields = [new Node("a"), new Node("b")];
    const result = match(["a"], fields.map(f => ({node: f, name: f.text})));
    return Probe.check(result);
  }
}`}, []string{"input.ts"})
	if got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())"); got != "a=a,b=?" {
		t.Fatalf("Go %q", got)
	}
}
