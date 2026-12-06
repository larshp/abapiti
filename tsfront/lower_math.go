package tsfront

import (
	"math"

	"github.com/oisee/abapiti/hir"
	"github.com/oisee/abapiti/internal/tsgo/ast"
)

var mathUnaryOps = map[string]string{"ceil": "number.ceil", "floor": "number.floor", "abs": "number.abs"}

// Numeric-only Math.ceil/floor/abs keep IEEE-754 results, including signed
// zero, NaN and infinities. ToNumber objects/strings and spread arguments refuse.
func (l *lowerer) mathCeilCall(n *ast.Node) (*hir.Expr, bool) {
	if !l.unprunedFeatures {
		return nil, false
	}
	callee := n.Expression()
	if callee == nil || callee.Kind != ast.KindPropertyAccessExpression {
		return nil, false
	}
	name := callee.Name().Text()
	op, ok := mathUnaryOps[name]
	if !ok {
		return nil, false
	}
	receiver := callee.Expression()
	if receiver.Kind != ast.KindIdentifier || receiver.Text() != "Math" {
		return nil, false
	}
	// A global can merge library and user declarations. Dispatch only when
	// the complete binding has library provenance; one declaration is insufficient.
	if !l.librarySymbol(l.resolve(receiver)) {
		return nil, false
	}
	args := n.Arguments()
	if len(args) != 1 || args[0].Kind == ast.KindSpreadElement {
		l.diagf(n, "unsupported-call", "Math.%s requires exactly one numeric argument", name)
		return nil, true
	}
	x := l.expr(args[0])
	if x == nil {
		return nil, true
	}
	if x.Type.Kind != hir.Number && x.Type.Kind != hir.I32 && x.Type.Kind != hir.I64 {
		l.diagf(n, "unsupported-call", "Math.%s input coercion is unsupported", name)
		return nil, true
	}
	return l.rtOp(op, l.coerce(x, hir.T(hir.Number)), hir.T(hir.Number)), true
}

// numberIsIntegerCall lowers Number.isInteger on a numeric argument: finite
// and equal to its floor. Non-number arguments (always false in JavaScript)
// refuse rather than guess the static type.
func (l *lowerer) numberIsIntegerCall(n *ast.Node) (*hir.Expr, bool) {
	if !l.unprunedFeatures {
		return nil, false
	}
	callee := n.Expression()
	if callee == nil || callee.Kind != ast.KindPropertyAccessExpression || callee.Name().Text() != "isInteger" {
		return nil, false
	}
	receiver := callee.Expression()
	if receiver.Kind != ast.KindIdentifier || receiver.Text() != "Number" || !l.librarySymbol(l.resolve(receiver)) {
		return nil, false
	}
	args := n.Arguments()
	if len(args) != 1 || args[0].Kind == ast.KindSpreadElement {
		l.diagf(n, "unsupported-call", "Number.isInteger requires exactly one numeric argument")
		return nil, true
	}
	x := l.expr(args[0])
	if x == nil {
		return nil, true
	}
	switch x.Type.Kind {
	case hir.I32, hir.I64:
		return &hir.Expr{Kind: hir.Seq, Node: l.node(n), Type: hir.T(hir.Bool), Stmt: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: x}), Y: hir.L(hir.T(hir.Bool), true)}, true
	case hir.Number:
	default:
		l.diagf(n, "unsupported-call", "Number.isInteger on %s is not lowered", x.Type.Kind)
		return nil, true
	}
	number, b := hir.T(hir.Number), hir.T(hir.Bool)
	v := l.tempInit(n, number, x)
	finite := &hir.Expr{Kind: hir.Binary, Op: "<=", Type: b, X: l.rtOp("number.abs", v, number), Y: hir.L(number, math.MaxFloat64)}
	whole := &hir.Expr{Kind: hir.Binary, Op: "==", Type: b, X: l.rtOp("number.floor", v, number), Y: v}
	return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: "&&", Type: b, X: finite, Y: whole}, true
}
