package tsfront

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/oisee/abapiti/hir"
)

// MethodCallChain (2.120.136) narrows map lookups filtered for presence:
// `names.map(n => named.get(n)).filter(t => t !== undefined)`.
func TestFilteredReferenceArrayNarrowMatchesNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("Node is required for the narrowing oracle")
	}
	source := `class Item { constructor(private readonly name: string) {} public getName(): string { return this.name; } }
export class Probe {
  static pick(names: string[]): string {
    const named = new Map<string, Item>();
    named.set("a", new Item("A"));
    named.set("c", new Item("C"));
    const types: Item[] = names.map(n => named.get(n)).filter(t => t !== undefined);
    types.push(new Item("Z"));
    return types.map(i => i.getName()).join(",") + "#" + types.length;
  }
  static run(): string { return Probe.pick(["a", "b", "c", "a"]) + "|" + Probe.pick([]) + "|" + Probe.pick(["x"]); }
}`
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": source}, []string{"input.ts"})
	if _, err := emitABAP(t, prog); err != nil {
		t.Fatal(err)
	}
	got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())")
	oracle := filepath.Join(t.TempDir(), "oracle.ts")
	if err := os.WriteFile(oracle, []byte(strings.Replace(source, "constructor(private readonly name: string) {}", "private readonly name: string; constructor(name: string) { this.name = name; }", 1)+"\nconsole.log(Probe.run());\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", oracle).CombinedOutput()
	if err != nil {
		t.Fatalf("Node: %v: %s", err, out)
	}
	if want := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("Go %q, Node %q", got, want)
	}
}

// When.runSyntax (2.120.136) spreads references and optional references into
// one array: `[...direct, ...ors.map(o => o.find())]`.
func TestSpreadReferencesIntoOptionalArrayMatchesNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("Node is required for the spread oracle")
	}
	source := `class Item {
  private readonly name: string;
  constructor(name: string) { this.name = name; }
  public getName(): string { return this.name; }
  public find(): Item | undefined { return this.name.startsWith("x") ? undefined : new Item(this.name + "'"); }
}
export class Probe {
  static run(): string {
    const direct = [new Item("a"), new Item("b")];
    const ors = [new Item("c"), new Item("x"), new Item("d")];
    const values = [...direct, ...ors.map(o => o.find())];
    direct.push(new Item("late"));
    const shown = values.map(v => v === undefined ? "-" : v.getName()).join(",");
    return shown + "#" + values.length + "#" + values.includes(direct[0]) + "#" + values.includes(direct[2]);
  }
}`
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": source}, []string{"input.ts"})
	if err := emitWithoutWideningConcat(t, prog); err != nil {
		t.Fatal(err)
	}
	got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())")
	oracle := filepath.Join(t.TempDir(), "oracle.ts")
	if err := os.WriteFile(oracle, []byte(source+"\nconsole.log(Probe.run());\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", oracle).CombinedOutput()
	if err != nil {
		t.Fatalf("Node: %v: %s", err, out)
	}
	if want := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("Go %q, Node %q", got, want)
	}
}

// NoMandtInDatabaseOperations (2.120.136) joins `[...map.values()]` with
// `[map.get(key)]`: primitive elements spread into an optional-element array.
func TestSpreadPrimitivesIntoOptionalArrayMatchesNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("Node is required for the spread oracle")
	}
	source := `export class Probe {
  static pick(name: string, tables: Map<string, string>): string {
    const candidates = name === "MANDT" ? [...tables.values()] : [tables.get(name)];
    return candidates.map(c => c === undefined ? "-" : c).join(",") + "#" + candidates.length + "#" + candidates.some(c => c === undefined);
  }
  static run(): string {
    const tables = new Map<string, string>([["A", "t1"], ["B", "t2"]]);
    return [Probe.pick("MANDT", tables), Probe.pick("A", tables), Probe.pick("Z", tables), Probe.pick("MANDT", new Map<string, string>())].join("|");
  }
}`
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": source}, []string{"input.ts"})
	if err := emitWithoutWideningConcat(t, prog); err != nil {
		t.Fatal(err)
	}
	got := runGoHIR(t, prog, "fmt.Print("+goEntry("input.ts.Probe", "run")+"().String())")
	oracle := filepath.Join(t.TempDir(), "oracle.ts")
	if err := os.WriteFile(oracle, []byte(source+"\nconsole.log(Probe.run());\n"), 0600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", oracle).CombinedOutput()
	if err != nil {
		t.Fatalf("Node: %v: %s", err, out)
	}
	if want := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("Go %q, Node %q", got, want)
	}
}

// emitWithoutWideningConcat emits ABAP and checks every concat call: its
// receiver and argument must be declared with the same array class, because
// ABAP's concat parameter is typed with the receiver's element type. A spread
// of another element type must append converted elements instead.
func emitWithoutWideningConcat(t *testing.T, prog *hir.Program) error {
	t.Helper()
	files, err := emitABAP(t, prog)
	if err != nil {
		return err
	}
	decl := regexp.MustCompile(`DATA (\w+) TYPE REF TO (\w+)\.|DATA\((\w+)\) = CAST (\w+)\(`)
	call := regexp.MustCompile(`= (\w+)->concat\( p0 = (\w+) \)`)
	for name, src := range files {
		types := map[string]string{}
		for _, m := range decl.FindAllStringSubmatch(src, -1) {
			if m[1] != "" {
				types[m[1]] = m[2]
			} else {
				types[m[3]] = m[4]
			}
		}
		for _, m := range call.FindAllStringSubmatch(src, -1) {
			recv, arg := types[m[1]], types[m[2]]
			if recv == "" || arg == "" || recv != arg {
				t.Errorf("%s: %s concat receiver %s (%q) and argument %s (%q) differ", name, m[0], m[1], recv, m[2], arg)
			}
		}
	}
	return nil
}
