package tsfront

import "testing"

// Constructs @abaplint/core 2.120.136 started to use: each is compared with
// Node on the Go backend and must also emit ABAP.
func TestRepin2120136Constructs(t *testing.T) {
	source := `const MAX = 2 ** 30 - 1;
const BUILT = new Map([
  ["D16N", {text: "DECFLOAT16", length: "16"}],
  ["FLTP", {text: "FLTP", length: "16"}],
]);
class Decl { public name: string; constructor(name: string) { this.name = name; } }
class Holder {
  private static readonly names = new Set(["A", "B"]);
  public static has(s: string): boolean { return Holder.names.has(s); }
}
class Probe {
  static num(s: string): string {
    const v = Number(s);
    return Number.isInteger(v) && Math.abs(v) <= 2147483647 ? "int" + v : "other";
  }
  static floor(): string { return [Math.floor(7 / 2), Math.floor(-7 / 2), Math.floor(5), Math.abs(-3), Math.abs(4)].join(","); }
  static pad(): string { return "[" + "ab".padEnd(5, "-") + "|" + "abcdef".padEnd(3) + "|" + "x".padEnd(6, "12") + "]"; }
  static maps(): string {
    const m = new Map<string, number>();
    m.set("b", 1);
    m.set("a", 2);
    const keys = [...m.keys()].join("") + Array.from(m.keys()).length;
    m.clear();
    return keys + m.size;
  }
  static exec(): string {
    const regex = /<(\w+)>/g;
    let match: RegExpExecArray | null;
    let out = "";
    while ((match = regex.exec("<a> x <bc>")) !== null) {
      out += match[1] + ";";
    }
    return out;
  }
  static logical(flags: boolean[]): string {
    let seen = false;
    for (const f of flags) {
      seen ||= f;
    }
    return "" + seen;
  }
  static last = "";
  static fin(x: number): number {
    try {
      Probe.last = "in";
      return x * 2;
    } finally {
      Probe.last = Probe.last + "-out";
    }
  }
  static sw(k: string): string {
    let r = "";
    switch (k) {
      case "a":
      {
        const t = "A";
        r = t;
        break;
      }
      default:
        r = "?";
    }
    return r;
  }
  static tmpl(): string {
    return "a|b{c}".replace(/[\\|{}]/g, "\\$&") + " " + "it\\'s".replace(/\\(['\\])/g, "$1") + " " + "xx".replace(/y*/g, "[$&]");
  }
  static lastIndex(): string {
    const re = /x*/g;
    let n = 0;
    for (;;) {
      const m = re.exec("ab");
      if (m === null || n > 5) { break; }
      n++;
      if (m[0].length === 0) { re.lastIndex++; }
    }
    return "" + n;
  }
  static cb(): string {
    const names = new Map<string, string>();
    names.set("foo", "bar");
    const re = new RegExp("(foo)", "gi");
    return "FOO x foo".replace(re, found => {
      const n = names.get(found.toLowerCase())!;
      return found === found.toUpperCase() ? n.toUpperCase() : n;
    }) + "|" + "a1b2".replace(/[0-9]/g, () => "#") + "|" + "&1 and &1".replace(new RegExp("&1", "g"), () => "$'");
  }
  static arrays(): string {
    const xs = ["a"];
    const n = xs.push("b", "c");
    const ys = ["p", "q", "r", "s"];
    const removed = ys.splice(1, 2, "X", "Y", "Z");
    const zs = ["p", "q"];
    zs.splice(-1, 1, "M", "N");
    return xs.join("") + n + ys.join("") + removed.join("") + zs.join("");
  }
  static mapsFrom(): string {
    const declared = [new Decl("a"), new Decl("b"), new Decl("A")];
    const byName = new Map(declared.map(d => [d.name.toUpperCase(), d]));
    const copy = new Map(byName);
    copy.delete("B");
    return (BUILT.get("FLTP")?.text ?? "-") + byName.size + (byName.get("A")?.name ?? "-") + copy.size + byName.size;
  }
  static run(): string {
    return MAX + " " + Holder.has("A") + " " + Holder.has("C") + " " + Probe.num(" 42 ") + " " + Probe.num("") + " " + Probe.num("1e3") + " " + Probe.num("4294967296") + " " +
      Probe.floor() + " " + Probe.pad() + " " + Probe.maps() + " " + Probe.exec() + " " + Probe.logical([false, true, false]) + " " + Probe.logical([]) + " " +
      Probe.fin(21) + " " + Probe.last + " " + Probe.sw("a") + " " + Probe.sw("b") + " " + Probe.tmpl() + " " + Probe.lastIndex() + " " + Probe.cb() + " " + Probe.arrays() + " " + Probe.mapsFrom();
  }
}`
	p := lowerStatementsProbe(t, map[string]string{"probe.ts": source}, []string{"probe.ts"})
	if _, err := emitABAP(t, p); err != nil {
		t.Fatal(err)
	}
	conditionalMatchesNode(t, source, p, "Probe")
}
