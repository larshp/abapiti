package golang

import (
	"github.com/oisee/abapiti/hir"
)

// A fresh, unaliased temporary used only by pushes and this one narrowing
// has no observable identity before conversion. Repack its present values;
// absent values remain an explicit failure. Reference elements move from their
// concrete storage to the shared reference-array storage. General views are refused.
func (b *body) freshOptionalArray(x *hir.Expr) bool {
	if x.X.Kind != hir.Local || x.Type.Kind != hir.Array || x.X.Type.Kind != hir.Array {
		return false
	}
	src := x.X.Type.Args[0]
	if src.Kind != hir.Optional || !src.Args[0].Equal(x.Type.Args[0]) {
		return false
	}

	var sequence *hir.Expr
	walkStmt(b.m.Body, func(*hir.Stmt) {}, func(v, _ *hir.Expr) {
		if v.Kind == hir.Seq && v.Y == x {
			sequence = v
		}
	})
	if sequence == nil {
		return false
	}
	name := x.X.Name
	declarations := 0
	valid := true
	allowed := map[*hir.Expr]bool{x.X: true}
	declaration := func(s *hir.Stmt) {
		if s.Kind == hir.VarDecl && s.Name == name {
			declarations++
			if s.X == nil || s.X.Kind != hir.New || !s.X.Type.Equal(x.X.Type) || len(s.X.Args) != 0 {
				valid = false
			}
		}
	}
	walkStmt(sequence.Stmt, declaration, func(v, parent *hir.Expr) {
		if v.Stmt != nil {
			walkStmt(v.Stmt, declaration, func(*hir.Expr, *hir.Expr) {})
		}
		if v.Kind == hir.Local && v.Name == name {
			if parent != nil && parent.Kind == hir.RuntimeOp && parent.Op == "array.push" && parent.X == v {
				allowed[v] = true
			} else {
				valid = false
			}
		}
	})
	walkStmt(b.m.Body, func(*hir.Stmt) {}, func(v, _ *hir.Expr) {
		if v.Kind == hir.Local && v.Name == name && !allowed[v] {
			valid = false
		}
	})
	return valid && declarations == 1
}

func refElement(t hir.Type) bool {
	return t.IsRef() || t.Kind == hir.Optional && t.Args[0].IsRef()
}

// `[...xs]` into an array of optional elements concatenates an argument
// whose elements lack the presence box (primitives) or, for references,
// whose elements use the shared reference storage. concat copies elements, so
// a converted copy of the argument (never stored) observes the same values;
// a nil reference or hole becomes undefined, which the optional element admits.
// Elements are read through get, so live (proxied) arguments convert as well.
func (b *body) convertingConcat(x *hir.Expr) (string, bool) {
	if x.Op != "array.concat" || len(x.Args) != 1 {
		return "", false
	}
	dst, src := x.X.Type, x.Args[0].Type
	if dst.Kind != hir.Array || src.Kind != hir.Array || arrayStorage(dst).Equal(arrayStorage(src)) {
		return "", false
	}
	if dst.Args[0].Kind != hir.Optional {
		return "", false
	}
	if !dst.Args[0].Args[0].IsRef() && dst.Args[0].Args[0].Equal(src.Args[0]) {
		// Primitive elements gain their presence box.
		return b.temp(x.Type, b.expr(x.X)+".concat(optionalArray("+b.expr(x.Args[0])+"))"), true
	}
	if !refElement(dst.Args[0]) || !src.Args[0].IsRef() {
		return "", false
	}
	a := b.expr(x.X)
	arg := b.expr(x.Args[0])
	return b.temp(x.Type, a+".concat(convertRefArray["+b.e.typ(arrayStorage(src).Args[0])+","+b.e.typ(dst.Args[0])+"]("+arg+"))"), true
}
