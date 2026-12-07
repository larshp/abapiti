package tsfront

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Upstream ClassDefinition walks the scope tree with a local arrow that
// passes itself to forEach: `const collect = (n) => {...; n.getChildren().forEach(collect);}`.
// A named callback receives (element, index, array) truncated to its parameters.
func TestRecursiveForEachCallbackMatchesNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("Node is required for the recursive callback oracle")
	}
	source := `export class Tree {
  public name: string;
  public children: Tree[];
  public constructor(name: string, children: Tree[]) { this.name = name; this.children = children; }
  public getChildren(): Tree[] { return this.children; }
}
export class Probe {
  static run(): string {
    const prefix = "n";
    const seen: string[] = [];
    const keep = (name: string) => name.startsWith(prefix);
    const collect = (n: Tree) => {
      if (keep(n.name)) {
        seen.push(n.name);
      }
      n.getChildren().forEach(collect);
    };
    const leaf = (name: string) => new Tree(name, []);
    collect(new Tree("n1", [new Tree("n2", [leaf("n3"), leaf("x4")]), leaf("n5"), new Tree("x6", [leaf("n7")])]));
    const record = (s: string, i: number) => { seen.push(s + i); };
    ["a", "b"].forEach(record);
    return seen.join(",");
  }
}`
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": source}, []string{"input.ts"})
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
