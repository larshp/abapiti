package tsfront

import (
	"strings"
	"testing"

	"github.com/oisee/abapiti/hir"
	"github.com/oisee/abapiti/tsfront/overrides"
)

// prunedProbe lowers source as the coverage-pruned (zabapgit) build does:
// no function values, no unpruned-only features.
func prunedProbe(t *testing.T, source string, options LowerOptions, entries ...overrides.Entry) (*hir.Program, []LowerDiagnostic) {
	t.Helper()
	p := integerProbe(t, source)
	registry, err := overrides.New(entries...)
	if err != nil {
		t.Fatal(err)
	}
	coverage := &Reachability{Schema: 2, Workloads: []string{"unit"}}
	prog, diags, err := p.lowerWithOptions([]string{"probe.ts"}, registry, coverage, options)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if !strings.HasPrefix(d.Category, "note-") {
			t.Fatal(d)
		}
	}
	if errs := hir.Verify(prog); len(errs) > 0 {
		t.Fatal(errs)
	}
	return prog, diags
}

func prunedClass(t *testing.T, prog *hir.Program, name string) *hir.Class {
	t.Helper()
	for _, c := range prog.Classes {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("class %s not lowered", name)
	return nil
}

// A recursive local arrow passed by name to forEach is called directly per
// element: the pruned build has no function values.
func TestPrunedForEachLocalFunction(t *testing.T) {
	prog, _ := prunedProbe(t, `
export class Tree {
  public children: Tree[] = [];
  public static count(root: Tree): number {
    const seen: Tree[] = [];
    const collect = (n: Tree) => {
      seen.push(n);
      n.children.forEach(collect);
    };
    collect(root);
    return seen.length;
  }
}
`, LowerOptions{})
	calls := 0
	for _, m := range prunedClass(t, prog, "probe.ts.Tree").Methods {
		walkNumberStmt(m.Body, func(*hir.Stmt) {}, func(e *hir.Expr) {
			if (e.Kind == hir.DirectCall || e.Kind == hir.VirtualCall) && e.Name == "fn_collect" {
				calls++
			}
		})
	}
	if calls != 2 {
		t.Fatalf("want the outer call and one per-element call of the lifted collect, got %d", calls)
	}
}

// A subclass redeclaring an inherited field with the same type keeps one
// field; its initializer assigns the inherited one.
func TestPrunedRedeclaredFieldIsInherited(t *testing.T) {
	prog, _ := prunedProbe(t, `
export class Base { public severity?: string = "Error"; }
export class Derived extends Base { public severity?: string = "Warning"; }
export function severityOf(): string | undefined { return new Derived().severity; }
`, LowerOptions{})
	if fields := prunedClass(t, prog, "probe.ts.Derived").Fields; len(fields) != 0 {
		t.Fatalf("redeclared field kept: %v", fields)
	}
}

// A function-typed parameter is an opaque object reference in the pruned
// build, not an empty shape or an all-optional data interface.
func TestPrunedFunctionTypeIsOpaque(t *testing.T) {
	prog, _ := prunedProbe(t, `
export interface Settings { observations?: boolean }
export function observed(s: Settings): boolean { return s.observations === true; }
type Lookup = (code: string) => number | undefined;
export class Probe {
  public static keep(lookup: Lookup): Lookup { return lookup; }
}
`, LowerOptions{})
	for _, m := range prunedClass(t, prog, "probe.ts.Probe").Methods {
		if m.Name == "keep" && !m.Params[0].Type.Equal(hir.Ref(hir.RootObject)) {
			t.Fatalf("function type lowered as %s", m.Params[0].Type)
		}
	}
}

// new Map with literal [key, value] rows needs only map.set.
func TestPrunedMapLiteralRows(t *testing.T) {
	prunedProbe(t, `
const NAMES = new Map([["A", "alpha"], ["B", "beta"]]);
export function nameOf(key: string): string { return NAMES.get(key) ?? key; }
`, LowerOptions{})
}

// An optional interface reference compares by identity with a class
// reference implementing it.
func TestPrunedOptionalInterfaceIdentity(t *testing.T) {
	prunedProbe(t, `
export interface Thing { name(): string }
export class Box implements Thing { public name(): string { return "box"; } }
export function same(found: Thing | undefined, box: Box): boolean { return found === box; }
`, LowerOptions{})
}

// A module-level variable is keyed by its own name; its annotations override
// type arguments of the initializer.
func TestPrunedModuleVariableOverride(t *testing.T) {
	source := `
export class A {}
export class B {}
const CLASSES = new Set<unknown>([A, B]);
export function known(value: object): boolean { return CLASSES.has(value.constructor); }
`
	declaration := "CLASSES = new Set<unknown>([A, B])"
	prog, _ := prunedProbe(t, source, LowerOptions{}, overrides.Entry{ID: "probe-classes", Key: overrides.Key{File: "probe.ts", Symbol: "CLASSES", Kind: "KindVariableDeclaration"}, SHA256: overrides.Fingerprint(declaration),
		Rationale: "the set holds classes", Patterns: &overrides.Patterns{Annotations: map[string]hir.Type{"unknown": hir.T(hir.ClassValue)}}})
	want := hir.T(hir.OrderedSet, hir.T(hir.ClassValue))
	for _, c := range prog.Classes {
		for _, f := range c.Fields {
			if f.Name == "CLASSES" && !f.Type.Equal(want) {
				t.Fatalf("CLASSES lowered as %s", f.Type)
			}
		}
	}
}

// An expression override replaces an integer hazard: the reviewed override,
// not the source arithmetic, decides the integer semantics. Locals the
// override reads follow the renaming of a shadowing source binding.
func TestPrunedExpressionOverrideSkipsIntegerHazard(t *testing.T) {
	source := `
export function halves(items: number[]): number {
  let total = 0;
  {
    const e = 1;
    total += e;
  }
  {
    const e = items.length;
    total += Math.floor(e / 2);
  }
  return total;
}
`
	body := source[strings.Index(source, "export function"):]
	body = body[:strings.LastIndex(body, "}")+1]
	// Stands in for a reviewed integer form; only the binding matters here.
	element := func() *hir.Expr { return hir.V("e", hir.T(hir.Number)) }
	prog, _ := prunedProbe(t, source, LowerOptions{AssumeOnlyIntegerCalculations: true}, overrides.Entry{ID: "probe-halves", Key: overrides.Key{File: "probe.ts", Symbol: "halves", Kind: "KindFunctionDeclaration"}, SHA256: overrides.Fingerprint(body),
		Rationale: "probe", Patterns: &overrides.Patterns{Expressions: map[string]func() *hir.Expr{"Math.floor(e / 2)": element}}})
	// The second e is renamed apart from the first; the override's read
	// must follow it, or it would read the first block's binding.
	declared := []string{}
	reads := map[string]bool{}
	for _, c := range prog.Classes {
		for _, m := range c.Methods {
			if m.Name != "halves" {
				continue
			}
			walkNumberStmt(m.Body, func(s *hir.Stmt) {
				if s.Kind == hir.VarDecl && s.Name != "total" {
					declared = append(declared, s.Name)
				}
			}, func(e *hir.Expr) {
				if e.Kind == hir.Local {
					reads[e.Name] = true
				}
			})
		}
	}
	if len(declared) != 2 || declared[1] == "e" || !reads[declared[1]] {
		t.Fatalf("override read does not follow the renamed binding: declared %v, reads %v", declared, reads)
	}
}
