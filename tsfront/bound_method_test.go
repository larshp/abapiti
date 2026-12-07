package tsfront

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Upstream MethodParameters picks `typeUtils.isAssignableStrict.bind(typeUtils)`
// or an arrow as the same function-typed local, then calls it.
func TestBoundMethodValueMatchesNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Fatal("Node is required for the bound method oracle")
	}
	source := `export class Utils {
  private limit: number;
  public constructor(limit: number) { this.limit = limit; }
  public fits(a: number, b: number, strict?: boolean): boolean { return strict === true ? a + b < this.limit : a + b <= this.limit; }
}
export class Loose extends Utils {
  public fits(a: number, b: number, strict?: boolean): boolean { return strict !== true && a > 0 && b > 0; }
}
export class Probe {
  static check(utils: Utils, loose: boolean): string {
    const fits = loose
      ? (a: number, b: number) => a !== b
      : utils.fits.bind(utils);
    return [fits(1, 2), fits(5, 5), fits(9, 9)].join("/");
  }
  static run(): string {
    return [Probe.check(new Utils(10), false), Probe.check(new Utils(10), true), Probe.check(new Loose(0), false)].join(",");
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
