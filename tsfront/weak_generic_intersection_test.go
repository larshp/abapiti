package tsfront

import (
	"strings"
	"testing"

	"github.com/oisee/abapiti/hir"
)

// Constructs abaplint core started to use after 2.120.56: WeakMap/WeakSet
// fields, an unconstrained generic alias and function, and a discriminated
// union written as an intersection with a union (which TypeScript
// distributes into a union of intersections).
func TestWeakCollectionsGenericsAndIntersections(t *testing.T) {
	const source = `export class Node { constructor(public readonly s: string) {} }
export type Entity = {name: string, token: Node} & ({kind: "entity" | "path", parameters: Node[]} | {kind: "function"});
export type Read = {entity: Entity, name: string, alias: string | undefined};
export type Supplied<T> = {node: T, name: string};
export function match<T>(xs: readonly {node: T, name: string}[]): Supplied<T>[] { return xs.map(x => ({...x})); }
export class Scope {
  private readonly names: WeakMap<Node, Map<string, number>> = new WeakMap();
  private static readonly seen = new WeakSet<Node>();
  public put(n: Node): number { const m = this.names.get(n) ?? new Map<string, number>(); m.set("a", 1); this.names.set(n, m); Scope.seen.add(n); return m.size; }
  public has(n: Node): boolean { return Scope.seen.has(n) && this.names.has(n); }
}
export class Probe {
  static read(e: Entity): Read { return {entity: e, name: e.name, alias: undefined}; }
  static kind(r: Read): string { return r.entity.kind === "function" ? "f" : r.entity.kind + r.entity.parameters.length; }
  static sup(s: Supplied<Node>[]): string { return s[0].node.s; }
}
`
	p, ds := lspProbe(t, source)
	for _, d := range ds {
		if strings.HasPrefix(d.Category, "unsupported") {
			t.Errorf("%s %s %s", d.Category, d.Loc, d.Message)
		}
	}
	for _, c := range p.Classes {
		for _, f := range c.Fields {
			if f.Type.Kind == hir.Void {
				t.Errorf("void field %s.%s", c.Name, f.Name)
			}
			if c.Name == "main.ts.Scope" && f.Name == "names" && f.Type.Kind != hir.OrderedMap {
				t.Errorf("WeakMap field lowered as %s", f.Type)
			}
			if c.Name == "main.ts.Scope" && f.Name == "seen" && f.Type.Kind != hir.OrderedSet {
				t.Errorf("WeakSet field lowered as %s", f.Type)
			}
			if c.Name == "main.ts.Supplied" && f.Name == "node" && f.Type.Kind != hir.Dynamic {
				t.Errorf("unconstrained T lowered as %s", f.Type)
			}
		}
	}
}
