package tsfront

import (
	"fmt"
	"testing"
)

func TestGoObjectRootConstructor(t *testing.T) {
	t.Setenv("ABAPITI_ASSUME_INT", "1")
	p := lowerStatementsProbe(t, map[string]string{"probe.ts": `
 class Item {}
 class Other {}
 class Probe {
 static inspect(value: object): string { return value.constructor.name; }
 static optional(value?: object): string { const ctor = value?.constructor?.name; return ctor === undefined ? "absent" : ctor; }
 static run(): string { return Probe.inspect(new Item()) + ":" + Probe.inspect(new Other()) + ":" + Probe.optional(new Item()) + ":" + Probe.optional(); }
 }`}, []string{"probe.ts"})
	if got := runGoHIR(t, p, fmt.Sprintf("fmt.Println(%s())", goEntry("probe.ts.Probe", "run"))); got != "Item:Other:Item:absent\n" {
		t.Fatal(got)
	}
}
