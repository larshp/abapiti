package tsfront

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Upstream AbstractToken interns token strings in a module `let` Map that is
// replaced when full. A module `let` with an initializer is module-owned static
// storage, initialized by the module initializer before first use.
func TestModuleLetMatchesNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("Node is required for the module let oracle")
	}
	source := `let interned = new Map<string, string>();
let count = 0;
let label = "start";
function intern(str: string): string {
  const found = interned.get(str);
  if (found !== undefined) { return found + "!"; }
  if (interned.size >= 2) { interned = new Map<string, string>(); label = "reset"; }
  interned.set(str, str);
  count++;
  return str;
}
export class Probe {
  static run(): string {
    const out = [intern("a"), intern("b"), intern("a"), intern("c"), intern("a"), intern("c")].join(",");
    return out + "/" + count + "/" + label + "/" + interned.size;
  }
}`
	prog := lowerStatementsProbe(t, map[string]string{"input.ts": source}, []string{"input.ts"})
	if _, err := emitABAP(t, prog); err != nil {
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

	// An exported let is a live binding: the importer reads the current value.
	cross := lowerStatementsProbe(t, map[string]string{
		"state.ts": `export let level = 1;
export function raise(): void { level = level * 10; }`,
		"main.ts": `import {level, raise} from "./state";
export class Probe { static run(): string { const before = level; raise(); raise(); return before + ":" + level; } }`,
	}, []string{"state.ts", "main.ts"})
	if got := runGoHIR(t, cross, "fmt.Print("+goEntry("main.ts.Probe", "run")+"().String())"); got != "1:100" {
		t.Fatalf("live binding: %q", got)
	}

	// Statements before super() run before the base field initializers.
	reorder := lowerStatementsProbe(t, map[string]string{"input.ts": `let count: number = 0;
export class Base { public trace: number = count; public constructor() {} public run(): number { return this.trace; } }
export class Probe extends Base { public constructor() { count = count + 1; super(); } }
export class Main { static run(): string { return new Probe().run() + ":" + new Probe().run(); } }`}, []string{"input.ts"})
	if got := runGoHIR(t, reorder, "fmt.Print("+goEntry("input.ts.Main", "run")+"().String())"); got != "1:2" {
		t.Fatalf("super reorder: %q", got)
	}

	for _, refused := range []string{
		`var hoisted = 1; export class Probe { static run(): number { hoisted++; return hoisted; } }`,
		`let unset: number; export class Probe { static run(): number { unset = 1; return unset; } }`,
	} {
		requireDiagnostic(t, sourceProbe(t, refused), "unsupported-top-level")
	}
}
