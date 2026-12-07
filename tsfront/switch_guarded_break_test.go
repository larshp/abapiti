package tsfront

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Upstream Source.runSyntax ends a CONV clause early from inside an if:
// `case "CONV": { const t = ...; if (c) { ...; break; } ...; break; }`.
func TestSwitchGuardedBreakMatchesNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("Node is required for the guarded break oracle")
	}
	source := `export class Probe {
  static pick(kind: string, n: number): string {
    let out = "start";
    switch (kind) {
      case "A":
      {
        const twice = n * 2;
        if (twice > 10) {
          out = "big" + twice;
          break;
        }
        if (twice < 0) {
          out = "neg";
          break;
        }
        out = "small" + twice;
        break;
      }
      case "B":
        if (n === 1) {
          out = "one";
          break;
        }
        out = "other";
        break;
      default:
        out = "default";
    }
    return out + "/" + kind;
  }
  static run(): string {
    return [Probe.pick("A", 7), Probe.pick("A", -1), Probe.pick("A", 2), Probe.pick("B", 1), Probe.pick("B", 2), Probe.pick("C", 0)].join(",");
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
	// A break that is not the last statement of its branch still refuses.
	requireDiagnostic(t, sourceProbe(t, `export class P { static f(k: string, n: number): number {
  let r = 0;
  switch (k) { case "a": if (n > 1) { r = 1; if (n > 2) { break; } r = 2; } r = 3; break; }
  return r; } }`), "unsupported-statement")
}
