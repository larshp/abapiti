package tsfront

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/oisee/abapiti/internal/tsgo/ast"
	"github.com/oisee/abapiti/internal/tsgo/scanner"
	"github.com/oisee/abapiti/tsfront/overrides"
)

// Validate all selected source spans before lowering. A deleted or ambiguous
// target is stale too; no changed source can silently fall back to generic code.
// Every stale override is reported at once, so a re-pin sees the whole list.
func (l *lowerer) validateOverrides(files []string, registry *overrides.Registry) error {
	if len(registry.Inventory()) == 0 {
		return nil
	}
	seen := map[string]int{}
	selected := map[string]bool{}
	var stale []error
	staleKeys := map[overrides.Key]bool{}
	for _, name := range files {
		f, ok := l.prog.File(name)
		if !ok {
			continue
		}
		rel, _ := filepath.Rel(l.prog.configDir, f.FileName())
		rel = filepath.ToSlash(rel)
		selected[rel] = true
		var walk func(*ast.Node, string)
		walk = func(n *ast.Node, symbol string) {
			if n == nil {
				return
			}
			switch n.Kind {
			case ast.KindClassDeclaration, ast.KindInterfaceDeclaration, ast.KindFunctionDeclaration, ast.KindMethodDeclaration, ast.KindMethodSignature, ast.KindPropertyDeclaration:
				if n.Name() != nil && (n.Name().Kind == ast.KindIdentifier || n.Name().Kind == ast.KindStringLiteral) {
					if (n.Kind == ast.KindMethodDeclaration || n.Kind == ast.KindMethodSignature || n.Kind == ast.KindPropertyDeclaration) && symbol != "" {
						symbol += "." + n.Name().Text()
					} else {
						symbol = n.Name().Text()
					}
				}
			}
			// A module-level variable is keyed by its own name; its
			// initializer keeps the module (empty) symbol for nested keys.
			keySymbol := symbol
			if n.Kind == ast.KindVariableDeclaration && symbol == "" && n.Name() != nil && n.Name().Kind == ast.KindIdentifier {
				keySymbol = n.Name().Text()
			}
			key := overrides.Key{File: rel, Symbol: keySymbol, Kind: n.Kind.String()}
			start := scanner.GetTokenPosOfNode(n, f, false)
			entry, ok, err := registry.Lookup(key, f.Text()[start:n.End()], l.prog.locString(f, start))
			if err != nil {
				stale = append(stale, err)
				staleKeys[key] = true
			}
			if ok && err == nil {
				seen[entry.ID]++
				l.overrides[n] = entry
			}
			n.ForEachChild(func(c *ast.Node) bool { walk(c, symbol); return false })
		}
		for _, n := range f.Statements.Nodes {
			walk(n, "")
		}
	}
	for _, entry := range registry.Inventory() {
		if selected[entry.Key.File] && !staleKeys[entry.Key] && seen[entry.ID] != 1 {
			stale = append(stale, fmt.Errorf("override %s is stale: target occurs %d times at %s (%s)", entry.ID, seen[entry.ID], entry.Key.File, entry.Key.Symbol))
		}
	}
	return errors.Join(stale...)
}
