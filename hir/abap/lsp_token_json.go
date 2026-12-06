package abap

import (
	"strings"

	"github.com/oisee/abapiti/hir"
)

// The LSP debug dump needs native lexer tokens, Position, and file-information
// Identifier values. Keep this certificate local to those families: ordinary
// class layout is not an own-
// property proof. Validate every constructor in base-first insertion order;
// parameters are permitted, but this must not escape during initialization.
func (e *emitter) lspTokenJSONOrder(c *hir.Class) ([]string, bool) {
	if c == nil {
		return nil, false
	}
	root := c
	for root.Super != "" {
		root = e.classBy(root.Super)
		if root == nil {
			return nil, false
		}
	}
	if root.Name != "src/abap/1_lexer/tokens/abstract_token.ts.AbstractToken" && root.Name != "src/position.ts.Position" && root.Name != "src/abap/4_file_information/_identifier.ts.Identifier" {
		return nil, false
	}
	var chain []*hir.Class
	for p := c; p != nil; p = e.classBy(p.Super) {
		chain = append(chain, p)
	}
	var order []string
	seen := map[string]bool{}
	for i := len(chain) - 1; i >= 0; i-- {
		p := chain[i]
		// ViewUnsafe can be sealed by a structural assertion elsewhere in
		// the closure. Nominal constructor fields do not use that adapter.
		if p.Structural || p.PrototypeAccessors || p.Scoped || p.CoercionUnsafe || p.UndefinedDefineFields || !jsonKeyNamesSafe(p) {
			return nil, false
		}
		for _, m := range p.Methods {
			if !m.Static && (m.Name == "toJSON" || m.Name == "get.toJSON") {
				return nil, false
			}
		}
		var declared, assigned []string
		optional := map[string]bool{}
		for _, f := range p.Fields {
			if !f.Static {
				// Native deletion refuses required slots. Deletable slots can
				// be reinserted in a different order, which this certificate
				// does not track; keep those layouts outside its domain.
				typ := e.semanticFieldType(p, f)
				if typ.Kind == hir.Dynamic {
					return nil, false
				}
				// A readonly optional reference can be neither deleted nor
				// reassigned, so its key is never reinserted: absent it is
				// omitted like JS undefined, present it keeps its place.
				if typ.Kind == hir.Optional && !(f.Readonly && typ.Args[0].IsRef()) {
					return nil, false
				}
				if typ.Kind == hir.Optional {
					optional[f.Name] = true
				}
				if strings.HasPrefix(f.Name, "#") || f.Name == "__proto__" {
					return nil, false
				}
				if seen[f.Name] {
					return nil, false
				}
				seen[f.Name] = true
				declared = append(declared, f.Name)
			}
		}
		valid, superCalls := true, 0
		var safeValue func(*hir.Expr) bool
		// Inlined calls carry statements that only bind fresh locals
		// (`inl_self = start`); they cannot observe or publish this.
		var safeStmt func(*hir.Stmt) bool
		safeStmt = func(s *hir.Stmt) bool {
			if s == nil {
				return true
			}
			switch s.Kind {
			case hir.Block:
				for _, child := range s.List {
					if !safeStmt(child) {
						return false
					}
				}
				return true
			case hir.VarDecl:
				return safeValue(s.X)
			case hir.Assign:
				return s.X != nil && s.X.Kind == hir.Local && safeValue(s.Y)
			}
			return false
		}
		safeValue = func(x *hir.Expr) bool {
			if x == nil {
				return true
			}
			if x.Kind == hir.This || !safeStmt(x.Stmt) {
				return false
			}
			if !safeValue(x.X) || !safeValue(x.Y) || !safeValue(x.Z) {
				return false
			}
			for _, a := range x.Args {
				if !safeValue(a) {
					return false
				}
			}
			return true
		}
		var visit func(*hir.Stmt)
		visit = func(s *hir.Stmt) {
			if s == nil {
				return
			}
			switch s.Kind {
			case hir.Block:
				for _, child := range s.List {
					visit(child)
				}
			case hir.Assign:
				if s.X == nil || s.X.Kind != hir.FieldGet || s.X.X == nil || s.X.X.Kind != hir.This || !safeValue(s.Y) {
					valid = false
					return
				}
				assigned = append(assigned, s.X.Name)
			case hir.If:
				// `if (cond) { this.optional = value; }`: the key exists only
				// when assigned, in the same place either way.
				body := s.Body
				if body != nil && body.Kind == hir.Block && len(body.List) == 1 {
					body = body.List[0]
				}
				if s.Else != nil || !safeValue(s.X) || body == nil || body.Kind != hir.Assign || body.X == nil || body.X.Kind != hir.FieldGet || body.X.X == nil || body.X.X.Kind != hir.This || !optional[body.X.Name] || !safeValue(body.Y) {
					valid = false
					return
				}
				assigned = append(assigned, body.X.Name)
			case hir.ExprStmt:
				if s.X == nil || s.X.Kind != hir.SuperCall || superCalls != 0 || len(assigned) != 0 || !safeValue(s.X) {
					valid = false
					return
				}
				superCalls++
			default:
				valid = false
			}
		}
		if p.Ctor != nil {
			visit(p.Ctor.Body)
		}
		if p.Super != "" && p.Ctor != nil && superCalls != 1 {
			return nil, false
		}
		if !valid || strings.Join(declared, "\x00") != strings.Join(assigned, "\x00") {
			return nil, false
		}
		order = append(order, declared...)
	}
	return order, true
}
