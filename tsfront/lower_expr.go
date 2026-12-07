package tsfront

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/oisee/abapiti/hir"
	"github.com/oisee/abapiti/internal/tsgo/ast"
	"github.com/oisee/abapiti/internal/tsgo/checker"
	"github.com/oisee/abapiti/internal/tsgo/scanner"
	"github.com/oisee/abapiti/internal/tsgo/stringutil"
)

// Expression lowering. Every expression is lowered to its natural HIR node
// first (locals and fields carry their declared type); the checker's type at
// the node is then compared with it, and flow narrowing (`if (x) ...`,
// `x === undefined` branches, dominating instanceof) becomes a hir.Narrow.

func (l *lowerer) rtOp(op string, x *hir.Expr, t hir.Type, args ...*hir.Expr) *hir.Expr {
	ps, result, ok := hir.RuntimeSignature(op, x.Type)
	if ok {
		for i, a := range args {
			if a != nil && i < len(ps) && ps[i].Kind == hir.I32 && a.Type.Kind == hir.Number {
				args[i] = &hir.Expr{Kind: hir.RuntimeOp, Node: a.Node, Op: "number.index", Type: hir.T(hir.I32), X: a}
			}
		}
		t = result
	}
	e := &hir.Expr{Kind: hir.RuntimeOp, Node: x.Node, Op: op, Type: t, X: x, Args: args}
	if t.Kind == hir.I32 {
		return &hir.Expr{Kind: hir.RuntimeOp, Node: x.Node, Op: "number.fromI32", Type: hir.T(hir.Number), X: e}
	}
	return e
}

// condition lowers an expression used where a boolean is required, applying
// JavaScript truthiness where the checker type is not boolean.
func (l *lowerer) condition(n *ast.Node) *hir.Expr {
	if n.Kind == ast.KindParenthesizedExpression {
		return l.condition(n.Expression())
	}
	if n.Kind == ast.KindBinaryExpression {
		b := n.AsBinaryExpression()
		if b.OperatorToken.Kind == ast.KindAmpersandAmpersandToken || b.OperatorToken.Kind == ast.KindBarBarToken {
			op := "&&"
			if b.OperatorToken.Kind == ast.KindBarBarToken {
				op = "||"
			}
			left := l.condition(b.Left)
			if value, ok := constantBool(left); ok && value == (op == "||") {
				// The right operand is never evaluated in JavaScript either.
				l.diagf(n, "note-short-circuit-constant", "condition decided by a constant left operand")
				return left
			}
			var right *hir.Expr
			if sym, typ, ok := l.definedGuard(b.Left); ok && op == "&&" {
				right = l.withGuard(sym, typ, func() *hir.Expr { return l.condition(b.Right) })
			} else {
				right = l.condition(b.Right)
			}
			if left == nil || right == nil {
				return nil
			}
			if value, ok := constantBool(right); ok && value == (op == "||") {
				// `a && false` / `a || true`: a is still evaluated, the
				// result is the constant.
				l.diagf(n, "note-short-circuit-constant", "condition decided by a constant right operand")
				return &hir.Expr{Kind: hir.Seq, Node: l.node(n), Type: hir.T(hir.Bool), Stmt: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: left}, &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: right}), Y: hir.L(hir.T(hir.Bool), value)}
			}
			return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Type: hir.T(hir.Bool), Op: op, X: left, Y: right}
		}
	}
	x := l.expr(n)
	if x == nil {
		return nil
	}
	x = l.observedArrayIndex(x)
	if x.Type.Kind == hir.Bool {
		return x
	}
	return &hir.Expr{Kind: hir.ToBoolean, Node: x.Node, Type: hir.T(hir.Bool), X: x}
}

func (l *lowerer) expr(n *ast.Node) *hir.Expr {
	if l.integerOptions.AssumeOnlyIntegerCalculations {
		if arg := l.integerNumberIdentity(n); arg != nil {
			return l.expr(arg)
		}
	}
	// A fingerprinted override replaces the expression, so the reviewed
	// override, not the source arithmetic, decides its integer semantics.
	override := l.expressionOverride(n)
	if l.integerOptions.AssumeOnlyIntegerCalculations && override == nil && !l.checkIntegerExpression(n) {
		return nil
	}
	for i := len(l.replacements) - 1; i >= 0; i-- {
		if l.replacements[i][0] == n {
			x, ok := l.replacements[i][1].(*hir.Expr)
			if !ok {
				panic("tsfront: replacement is not an expression")
			}
			return x
		}
	}
	saved := l.pend
	l.pend = nil
	var x *hir.Expr
	if override != nil {
		x = override()
		x.Node = l.node(n)
		l.bindOverrideLocals(n, &hir.Stmt{Kind: hir.ExprStmt, X: x})
	} else {
		if x == nil {
			if s, handled := l.sentinelExpr(n); handled {
				x = s
			} else {
				x = l.naturalExpr(n)
			}
		}
	}
	if x != nil && !l.settledCallUse(n, x) {
		x = nil
	}
	if x != nil {
		x = l.narrowedAt(n, x)
	}
	pre := l.pend
	l.pend = saved
	if x == nil {
		return nil
	}
	if len(pre) > 0 {
		return &hir.Expr{Kind: hir.Seq, Node: l.node(n), Type: x.Type, Y: x, Stmt: hir.B(pre...)}
	}
	return x
}

// narrowedAt wraps x when the checker's type at the node is a narrower
// reference type than x's natural type. Mapping failures are quiet here: the
// natural type (from the declaration registry) stands.
func (l *lowerer) narrowedAt(n *ast.Node, x *hir.Expr) *hir.Expr {
	if l.unprunedFeatures && n.Kind == ast.KindIdentifier && x.Type.Kind == hir.Optional && l.parameterMayBeAbsent(l.resolve(n)) {
		return x
	}
	if l.unprunedFeatures && n.Kind == ast.KindIdentifier && len(l.erasedScalars) > 0 && l.erasedScalars[l.resolve(n)] {
		return x
	}
	if l.unprunedFeatures && x.Kind == hir.FieldGet && x.Type.Kind == hir.Optional && l.literalPropertyAbsentSymbol(l.resolve(n)) && !l.requiredFieldUse(n) {
		// A required contextual declaration did not prove that erased literal
		// data was present. Consumers can check or convert it when needed.
		return x
	}
	if l.unprunedFeatures && (n.Kind == ast.KindArrowFunction || n.Kind == ast.KindFunctionExpression) {
		return x
	}
	if l.isGeneratorABIValue(x) || l.erasedCalls[x] {
		return x
	}
	if n.Kind == ast.KindIdentifier && len(l.overrideLocals) > 0 && l.overrideLocals[l.resolve(n)] {
		return x
	}
	if n.Kind == ast.KindIdentifier && len(l.widenedLets) > 0 && l.widenedLets[l.resolve(n)] {
		// The checker sees the declared sibling class; the local holds the
		// common base and may carry any of the assigned classes.
		return x
	}
	if n.Parent != nil && n.Parent.Kind == ast.KindBinaryExpression {
		b := n.Parent.AsBinaryExpression()
		if l.isUndefinedType(b.Left) || l.isUndefinedType(b.Right) || (b.Left == n && (b.OperatorToken.Kind == ast.KindInstanceOfKeyword || b.OperatorToken.Kind == ast.KindBarBarToken || b.OperatorToken.Kind == ast.KindAmpersandAmpersandToken || b.OperatorToken.Kind == ast.KindQuestionQuestionToken)) {
			return x
		}
	}
	// Contextual construction already selected the result type. Fresh object
	// literal types are structural views, not derived runtime classes.
	literal := n
	for literal.Kind == ast.KindParenthesizedExpression {
		literal = literal.Expression()
	}
	if literal.Kind == ast.KindObjectLiteralExpression || literal.Kind == ast.KindArrayLiteralExpression {
		return x
	}
	optionalAccess := n.Flags&ast.NodeFlagsOptionalChain != 0 ||
		(n.Kind == ast.KindCallExpression && n.Expression().Kind == ast.KindPropertyAccessExpression && n.Expression().AsPropertyAccessExpression().QuestionDotToken != nil) ||
		(n.Kind == ast.KindPropertyAccessExpression && n.AsPropertyAccessExpression().QuestionDotToken != nil)
	if optionalAccess && (!l.unprunedFeatures || !l.optionalChainFlowPresent(n)) {
		// A declared nonoptional type alone does not prove an erased value
		// present. Narrow a chain only when flow eliminated declared absence.
		return x
	}
	// An index signature does not prove that a particular key exists. Keep
	// lookup absence even when noUncheckedIndexedAccess is disabled upstream.
	keepAbsence := false
	if x.Type.Kind == hir.Optional && n.Kind == ast.KindElementAccessExpression {
		if !l.elementDeclaresAbsence(n) {
			keepAbsence = true
		}
	}
	if x.Type.Kind == hir.Optional && n.Kind == ast.KindIdentifier && !x.Type.Args[0].IsRef() {
		if sym := l.resolve(n); sym != nil {
			declared := l.ck.GetTypeOfSymbol(sym)
			if declared != nil && !declared.IsUnion() && sym.ValueDeclaration != nil && sym.ValueDeclaration.Kind == ast.KindVariableDeclaration {
				return x
			}
		}
	}
	t := l.ck.GetTypeAtLocation(n)
	if t == nil || t.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
		return x
	}
	base := x.Type
	if base.Kind == hir.Optional {
		base = base.Args[0]
	}
	if l.collectionShapes[base.Name] ||
		(base.Kind == hir.Array && len(base.Args) == 1 && (l.collectionShapes[base.Args[0].Name] || l.collectionElements[base.Args[0].String()])) ||
		(x.Kind == hir.FieldGet && x.X != nil && l.collectionShapes[x.X.Type.Name]) {
		// Structural inference may name only the first sibling. The collection
		// owns the physical base slot; that inferred name is not a downcast proof.
		return x
	}
	if base.Kind == hir.Array && checkerHasGenerator(t) {
		return x
	}
	before := len(l.diags)
	typ := l.mapCheckerType(n, t)
	if hasBlocking(l.diags[before:]) {
		l.diags = l.diags[:before] // quiet: narrowing is optional
		return x
	}
	l.diags = l.diags[:before]
	if l.shapeAliasOf(typ, x.Type) {
		// The checker's anonymous shape is a structural view of the local's
		// data class: only presence can be narrowed.
		if x.Type.Kind == hir.Optional && typ.Kind != hir.Optional {
			return &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: x.Type.Args[0], X: x}
		}
		return x
	}
	if x.Type.Kind == hir.ClassRef && typ.Kind == hir.ClassRef && strings.HasPrefix(typ.Name, "shape.") {
		var a, b *hir.Class
		for _, c := range l.out.Classes {
			if c.Name == x.Type.Name {
				a = c
			}
			if c.Name == typ.Name {
				b = c
			}
		}
		if a != nil && b != nil && len(a.Fields) == len(b.Fields) {
			// The checker's shape is the same row or a structural widening of
			// it (a field of class If viewed as interface IStructure): field
			// reads already widen, so keep the local's storage and identity.
			same := true
			for i, f := range a.Fields {
				same = same && f.Name == b.Fields[i].Name && (f.Type.Equal(b.Fields[i].Type) || l.acceptsType(b.Fields[i].Type, f.Type))
			}
			if same {
				return x
			}
		}
	}
	if l.integerOptions.TrapOnFailure && l.testShapeView(x.Type, typ) {
		// Contextual row construction retains its storage layout and object
		// identity. A narrower checker view is applied at each field read.
		return x
	}
	if keepAbsence && typ.Kind != hir.Optional {
		typ = hir.T(hir.Optional, typ)
	}
	return l.narrowed(n, x, typ)
}

func (l *lowerer) narrowed(n *ast.Node, x *hir.Expr, typ hir.Type) *hir.Expr {
	if l.unprunedFeatures && x.Type.Kind == hir.ClassValue {
		// Class/enum namespaces already have their value ABI. The checker's
		// anonymous property shape is not an instance or a downcast proof.
		return x
	}
	if typ.Kind == hir.Void || x.Type.Equal(typ) || ((x.Type.Kind == hir.Array || x.Type.Kind == hir.OrderedMap || x.Type.Kind == hir.OrderedSet) && typ.Kind != x.Type.Kind && typ.Kind != hir.Optional) {
		return x
	}
	if l.acceptsType(typ, x.Type) {
		return x
	}
	if x.Type.Kind == hir.Optional && len(x.Type.Args) == 1 && x.Type.Args[0].Kind == hir.Dynamic && typ.Kind != hir.Optional {
		x = &hir.Expr{Kind: hir.Narrow, Type: hir.T(hir.Dynamic), X: x}
	}
	if x.Type.Kind == hir.Dynamic && typ.Kind == hir.Bool {
		return l.rtOp("dynamic.asBoolean", x, typ)
	}
	if x.Type.Kind == hir.Dynamic && typ.Kind == hir.Number {
		return l.rtOp("dynamic.asNumber", x, typ)
	}
	if x.Type.Kind == hir.Dynamic && typ.Kind == hir.String {
		return l.rtOp("dynamic.asString", x, typ)
	}
	if x.Type.Kind == hir.Dynamic && typ.Kind == hir.ClassValue {
		return l.rtOp("dynamic.asClassValue", x, typ)
	}
	if x.Type.Kind == hir.Dynamic && (typ.Kind == hir.ClassRef || typ.Kind == hir.InterfaceRef || typ.Kind == hir.Array || typ.Kind == hir.OrderedMap || typ.Kind == hir.OrderedSet) {
		return l.dynamicReference(x, typ)
	}
	if typ.Kind == hir.InterfaceRef && l.ifaceClassBaseOf[typ.Name] != "" {
		base := x.Type
		if base.Kind == hir.Optional {
			base = base.Args[0]
		}
		if base.Kind == hir.ClassRef && l.acceptsType(base, hir.Ref(l.ifaceClassBaseOf[typ.Name])) {
			if x.Type.Kind == hir.Optional {
				x = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: base, X: x}
			}
			// The checker proved the constituent union after the source tests.
			// Its flat ABAP interface is a nominal view, not a HIR subclass.
			return &hir.Expr{Kind: hir.Cast, Node: l.node(n), Type: typ, X: x}
		}
	}
	if (typ.Kind == hir.Optional && x.Type.Kind == hir.Optional && typ.Args[0].IsRef() && l.acceptsType(x.Type.Args[0], typ.Args[0])) || (typ.Kind == hir.Array && x.Type.Kind == hir.Array && l.acceptsType(x.Type, typ)) || typ.Kind == hir.ClassRef || typ.Kind == hir.InterfaceRef || (x.Type.Kind == hir.Optional && len(x.Type.Args) == 1 && x.Type.Args[0].Equal(typ)) {
		return &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: typ, X: x}
	}
	return x
}

func (l *lowerer) naturalExpr(n *ast.Node) *hir.Expr {
	if n == nil {
		return nil
	}
	if matched, ok := l.pinnedMatchTest(n); ok {
		return matched
	}
	switch n.Kind {
	case ast.KindAwaitExpression:
		return l.awaitSettled(n)
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral:
		// Preflight already diagnosed lone units. Never pass them to HIR,
		// where ordinary Go rune conversion would irreversibly replace them.
		value := stringutil.CombineSurrogatePairs(n.Text())
		if hasLoneSurrogate(value) {
			return nil
		}
		return &hir.Expr{Kind: hir.Lit, Node: l.node(n), Type: hir.T(hir.String), Value: value}
	case ast.KindTemplateExpression:
		return l.templateExpr(n)
	case ast.KindTemplateHead, ast.KindTemplateMiddle, ast.KindTemplateTail:
		value := stringutil.CombineSurrogatePairs(n.Text())
		if hasLoneSurrogate(value) {
			return nil
		}
		return &hir.Expr{Kind: hir.Lit, Node: l.node(n), Type: hir.T(hir.String), Value: value}
	case ast.KindNumericLiteral:
		return l.numericLiteral(n, hir.T(hir.Number), 1)
	case ast.KindTrueKeyword:
		return hir.L(hir.T(hir.Bool), true)
	case ast.KindNullKeyword:
		return l.rtOp("dynamic.null", hir.L(hir.T(hir.I32), 0), hir.T(hir.Dynamic))
	case ast.KindFalseKeyword:
		return hir.L(hir.T(hir.Bool), false)
	case ast.KindTypeOfExpression:
		x, _ := l.typeofExpr(n)
		return x
	case ast.KindIdentifier:
		return l.identifier(n)
	case ast.KindDeleteExpression:
		operand := n.AsDeleteExpression().Expression
		var receiver, key *hir.Expr
		var receiverNode *ast.Node
		switch operand.Kind {
		case ast.KindElementAccessExpression:
			p := operand.AsElementAccessExpression()
			receiverNode = p.Expression
			receiver = l.expr(p.Expression)
			key = l.expr(p.ArgumentExpression)
		case ast.KindPropertyAccessExpression:
			p := operand.AsPropertyAccessExpression()
			receiverNode = p.Expression
			receiver = l.expr(p.Expression)
			key = hir.L(hir.T(hir.String), p.Name().Text())
		default:
			l.diagf(n, "unsupported-expr", "delete needs a record property")
			return nil
		}
		if receiver == nil || key == nil {
			return nil
		}
		if receiver.Type.Kind == hir.Array && numberType(key.Type) {
			return l.rtOp("array.delete", receiver, hir.T(hir.Bool), l.indexValue(key))
		}
		// Maps share the OrderedMap representation with records, but delete on a
		// Map only removes an own property, never an entry.
		if sym := l.ck.GetTypeAtLocation(receiverNode).Symbol(); sym != nil && libraryMapName(sym.Name) {
			l.diagf(n, "unsupported-expr", "delete on a Map does not remove its entries")
			return nil
		}
		base := receiver.Type
		if base.Kind == hir.Optional {
			base = base.Args[0]
		}
		if base.Kind == hir.OrderedMap && base.Args[0].Kind == hir.String && key.Type.Kind == hir.Number {
			key = l.primitiveString(n, key)
		}
		if base.Kind == hir.ClassRef || base.Kind == hir.Dynamic {
			if key.Type.Kind == hir.Number {
				key = l.primitiveString(n, key)
			}
			if key.Type.Kind != hir.String {
				l.diagf(n, "unsupported-expr", "delete requires a string property key")
				return nil
			}
			if receiver.Type.Kind == hir.Optional && operand.Flags&ast.NodeFlagsOptionalChain != 0 {
				saved := l.tempInit(n, receiver.Type, receiver)
				present := &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: base, X: saved}
				return &hir.Expr{Kind: hir.Conditional, Node: l.node(n), Type: hir.T(hir.Bool), X: &hir.Expr{Kind: hir.IsUndefined, Node: l.node(n), Type: hir.T(hir.Bool), X: saved}, Y: hir.L(hir.T(hir.Bool), true), Z: l.rtOp("dynamic.delete", l.coerce(present, hir.T(hir.Dynamic)), hir.T(hir.Bool), key)}
			}
			return l.rtOp("dynamic.delete", l.coerce(receiver, hir.T(hir.Dynamic)), hir.T(hir.Bool), key)
		}
		if base.Kind != hir.OrderedMap || !base.Args[0].Equal(key.Type) {
			l.diagf(n, "unsupported-expr", "delete supports ordinary lowered records only")
			return nil
		}
		if receiver.Type.Kind == hir.Optional {
			// `delete a[k]?.[m]` and `delete a[k][m]`: an absent record
			// deletes nothing and the expression is true.
			saved := l.tempInit(n, receiver.Type, receiver)
			present := &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: base, X: saved}
			return &hir.Expr{Kind: hir.Conditional, Node: l.node(n), Type: hir.T(hir.Bool), X: &hir.Expr{Kind: hir.IsUndefined, Node: l.node(n), Type: hir.T(hir.Bool), X: saved}, Y: hir.L(hir.T(hir.Bool), true), Z: l.rtOp("record.delete", present, hir.T(hir.Bool), key)}
		}
		return l.rtOp("record.delete", receiver, hir.T(hir.Bool), key)
	case ast.KindThisKeyword:
		return l.this(l.class)
	case ast.KindParenthesizedExpression:
		return l.expr(n.Expression())
	case ast.KindPropertyAccessExpression:
		if n.Flags&ast.NodeFlagsOptionalChain != 0 {
			return l.optionalChain(n)
		}
		return l.propertyAccess(n)
	case ast.KindCallExpression:
		if callee := n.Expression(); callee != nil && callee.Kind == ast.KindPropertyAccessExpression && n.Flags&ast.NodeFlagsOptionalChain != 0 {
			return l.optionalChain(n)
		}
		return l.call(n)
	case ast.KindNewExpression:
		return l.newExpression(n)
	case ast.KindBinaryExpression:
		return l.binary(n)
	case ast.KindPrefixUnaryExpression:
		return l.prefixUnary(n)
	case ast.KindPostfixUnaryExpression:
		u := n.AsPostfixUnaryExpression()
		return l.updateExpression(n, u.Operand, u.Operator, false)
	case ast.KindConditionalExpression:
		return l.conditionalExpression(n)
	case ast.KindAsExpression:
		return l.asExpression(n)
	case ast.KindSatisfiesExpression:
		old := l.hint
		l.hint = l.mapTypeNode(n.Type())
		x := l.expr(n.Expression())
		l.hint = old
		return x
	case ast.KindNonNullExpression:
		return l.expr(n.Expression())
	case ast.KindObjectLiteralExpression:
		return l.objectLiteral(n)
	case ast.KindArrayLiteralExpression:
		els := n.AsArrayLiteralExpression().Elements.Nodes
		if l.hint.Kind == hir.Optional && l.hint.Args[0].Kind == hir.Array {
			l.hint = l.hint.Args[0]
		}
		if len(els) == 0 {
			return l.emptyArrayLiteral(n)
		}
		if l.hint.Kind == hir.ClassRef && strings.HasPrefix(l.hint.Name, "tuple.") {
			// Construct positional fields in their individual contexts.
			tuple := l.hint
			c := shapeClassOf(l.out.Classes, tuple)
			if c == nil || c.Ctor == nil || len(c.Ctor.Params) != len(els) {
				l.diagf(n, "unsupported-array", "tuple arity does not match its context")
				return nil
			}
			var elems []*hir.Expr
			for i, el := range els {
				l.hint = c.Ctor.Params[i].Type
				x := l.expr(el)
				if x == nil {
					l.hint = tuple
					return nil
				}
				elems = append(elems, l.coerce(x, c.Ctor.Params[i].Type))
			}
			l.hint = tuple
			return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: tuple, Args: elems}
		}
		// Lower as a fresh array plus pushes; spreads concat; the prelude
		// carries the loop.
		hint := l.hint
		elem := hir.Type{}
		if hint.Kind == hir.Array {
			elem = hint.Args[0]
		} else {
			t := l.ck.GetContextualType(n, checker.ContextFlagsSkipBindingPatterns)
			if arr := l.singleArrayConstituent(t); arr != nil {
				t = arr
			}
			if t == nil || (!l.ck.IsArrayType(t) && !t.IsTupleType()) {
				t = l.ck.GetTypeAtLocation(n)
			}
			mapped := l.mapCheckerType(n, t)
			if l.ck.GetContextualType(n, checker.ContextFlagsSkipBindingPatterns) == nil {
				mapped = l.inferredCollectionType(n, mapped)
			}
			if mapped.Kind == hir.Array {
				elem = mapped.Args[0]
			}
		}
		if elem.Kind == "" || elem.Kind == hir.Void {
			mapped := l.mapCheckerType(n, l.ck.GetTypeAtLocation(n))
			if mapped.Kind != hir.Array {
				return nil
			}
			elem = mapped.Args[0]
		}
		typ := hir.T(hir.Array, elem)
		arr := l.tempVar(n, typ)
		for _, el := range els {
			if el.Kind == ast.KindSpreadElement {
				sv := l.expr(el.Expression())
				if sv != nil && l.generatorABIFor(sv.Type) != nil {
					sv = l.drainGenerator(sv)
				}
				if sv != nil && sv.Type.Kind == hir.OrderedSet {
					sv = l.rtOp("set.values", sv, hir.T(hir.Array, sv.Type.Args[0]))
				}
				if sv == nil || sv.Type.Kind != hir.Array {
					l.diagf(el, "unsupported-array", "spread element needs an array")
					return nil
				}
				if !sv.Type.Args[0].Equal(elem) {
					// array.concat needs equal element types (ABAP's parameter is
					// typed), so a spread of another element type, such as String
					// into Optional<String>, appends each converted element.
					l.serial++
					item := hir.V("s"+itoa(l.serial), sv.Type.Args[0])
					outer := l.pend
					l.pend = nil
					conv := l.coerce(item, elem)
					body := append(l.pend, &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(el),
						X: l.rtOp("array.push", arr, hir.T(hir.I32), conv)})
					l.pend = outer
					l.pendStmt(&hir.Stmt{Kind: hir.ForEach, Node: l.node(el), Name: item.Name, Type: item.Type, X: sv, Body: hir.B(body...)})
					continue
				}
				nxt := l.rtOp("array.concat", arr, typ, sv)
				l.serial++
				name := "a" + itoa(l.serial)
				l.declare(name, typ)
				l.pendStmt(&hir.Stmt{Kind: hir.VarDecl, Node: l.node(el), Name: name, Type: typ, X: nxt})
				arr = hir.V(name, typ)
				continue
			}
			l.hint = elem
			v := l.expr(el)
			l.hint = hint
			if v == nil {
				return nil
			}
			l.pendStmt(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(el),
				X: l.rtOp("array.push", arr, hir.T(hir.I32), l.coerce(v, elem))})
		}
		return arr
	case ast.KindRegularExpressionLiteral:
		return l.regexLiteral(n)
	case ast.KindElementAccessExpression:
		if e := n.AsElementAccessExpression(); e.QuestionDotToken != nil || n.Flags&ast.NodeFlagsOptionalChain != 0 {
			return l.optionalChain(n)
		}
		return l.elementAccess(n)
	case ast.KindArrowFunction, ast.KindFunctionExpression:
		return l.closureValue(n)
	}
	l.diagf(n, "unsupported-expr", "%s is not lowered", n.Kind.String())
	return nil
}

func (l *lowerer) numericLiteral(n *ast.Node, typ hir.Type, sign float64) *hir.Expr {
	located := l.integerOptions.AssumeOnlyIntegerCalculations && integerHazard(n) != ""
	if located && !l.checkIntegerExpression(n) {
		return nil
	}
	text := strings.ReplaceAll(n.Text(), "_", "")
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		if integer, intErr := strconv.ParseInt(text, 0, 64); intErr == nil {
			v, err = float64(integer), nil
		}
	}
	if err != nil {
		l.diagf(n, "unsupported-number", "numeric literal %s: %v", text, err)
		return nil
	}
	l.checkNumberLiteral(n, v*sign)
	x := hir.L(typ, v*sign)
	if located {
		x.Node = l.node(n)
	}
	return x
}

// identifier lowers a reference by resolving its symbol: locals and
// parameters first, then module values, then `undefined`.
func (l *lowerer) identifier(n *ast.Node) *hir.Expr {
	name := n.Text()
	for i := len(l.replacements) - 1; i >= 0; i-- {
		if node, ok := l.replacements[i][0].(*ast.Node); ok && node == n {
			x, ok := l.replacements[i][1].(*hir.Expr)
			if !ok {
				panic("tsfront: replacement is not an expression")
			}
			return x
		}
	}
	if t, ok := l.lookup(name); ok {
		if t.Kind == hir.Void {
			if value := l.functionValue(n); value != nil {
				return value
			}
		}
		x := hir.V(name, t)
		x.Node = l.node(n)
		if l.localSymbols == nil {
			l.localSymbols = map[*hir.Expr]*ast.Symbol{}
		}
		symbol := l.ck.GetSymbolAtLocation(n)
		if n.Parent != nil && n.Parent.Kind == ast.KindShorthandPropertyAssignment {
			// {type} names the property; the value is the local variable,
			// which the range pass may rename when it is shadowed.
			if value := l.ck.GetShorthandAssignmentValueSymbol(n.Parent); value != nil {
				symbol = value
			}
		}
		l.localSymbols[x] = symbol
		if l.localSymbolMethods == nil {
			l.localSymbolMethods = map[*hir.Expr]*hir.Method{}
		}
		l.localSymbolMethods[x] = l.method
		if t.Kind == hir.Optional && len(l.guards) > 0 {
			if typ, guarded := l.guards[l.resolve(n)]; guarded && t.Args[0].Equal(typ) {
				return &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: typ, X: x}
			}
		}
		return x
	}
	if value := l.functionValue(n); value != nil {
		return value
	}
	sym := l.resolve(n)
	if sym == nil {
		l.diagf(n, "unsupported-expr", "unresolved identifier %s", name)
		return nil
	}
	if sym.Name == "undefined" && sym.ValueDeclaration == nil {
		if l.hint.Kind == hir.Optional && len(l.hint.Args) == 1 {
			return &hir.Expr{Kind: hir.Lit, Node: l.node(n), Type: hir.T(hir.Optional, l.hint.Args[0])}
		}
		return &hir.Expr{Kind: hir.Lit, Node: l.node(n), Type: hir.T(hir.Optional, hir.T(hir.Dynamic))}
	}
	if owner, fieldName, ok := l.modvarOf(sym); ok {
		for _, mod := range l.out.Classes {
			if mod.Name != owner {
				continue
			}
			for _, f := range mod.Fields {
				if f.Name == fieldName {
					return l.testModuleRead(n, mod, fieldName, f.Type)
				}
			}
		}
	}
	if x, ok := l.enumNamespace(n); ok {
		return x
	}
	if x, ok := l.classValueRef(n); ok {
		return x
	}
	if x, ok := l.namespaceRef(n); ok {
		return x
	}
	l.diagf(n, "unsupported-expr", "identifier %s is not a lowered local or module value", name)
	return nil
}

// propertyAccess lowers member reads; call targets are handled in call.
func (l *lowerer) propertyAccess(n *ast.Node) *hir.Expr {
	if sym := l.resolve(n); sym != nil && sym.Flags&ast.SymbolFlagsMethod != 0 {
		if value := l.functionValue(n); value != nil {
			return value
		}
	}
	p := n.AsPropertyAccessExpression()
	if x, ok := l.enumNamespace(n); ok {
		return x
	}
	if x, ok := l.numberStatic(n, p); ok {
		return x
	}
	if x, ok := l.classValueRef(n); ok {
		return x
	}
	if x, ok := l.enumMember(n, p); ok {
		return x
	}
	if x, ok := l.ambientLiteral(n); ok {
		return x
	}
	if p.Expression.Kind == ast.KindIdentifier {
		symbol := l.resolve(p.Expression)
		if symbol != nil && symbol.Name == "Number" && l.librarySymbol(symbol) && l.classOf(symbol) == nil {
			switch p.Name().Text() {
			case "MAX_SAFE_INTEGER":
				return hir.L(hir.T(hir.Number), float64(9007199254740991))
			case "MIN_SAFE_INTEGER":
				return hir.L(hir.T(hir.Number), float64(-9007199254740991))
			}
		}
	}

	if x, ok := l.generatorResultProperty(n); ok {
		return x
	}
	sym := l.resolve(n)
	if sym != nil {
		for _, declaration := range sym.Declarations {
			if declaration.Kind != ast.KindGetAccessor {
				continue
			}
			if getter := l.methodOf(sym); getter != nil {
				if getter.Static {
					owner := l.classOf(sym.Parent)
					// Static bodies have no dynamic `this` ABI. An inherited
					// getter must not silently run with the declaring class as
					// receiver when JavaScript would bind the derived class.
					if owner != nil && p.Expression.Kind == ast.KindIdentifier && l.classOf(l.resolve(p.Expression)) == owner {
						return &hir.Expr{Kind: hir.DirectCall, Node: l.node(n), Owner: owner.Name, Name: getter.Name, Type: getter.Result}
					}
					l.diagf(n, "unsupported-expr", "static getter needs its declaring class as receiver")
					return nil
				} else {
					if p.Expression.Kind == ast.KindSuperKeyword {
						return &hir.Expr{Kind: hir.SuperCall, Node: l.node(n), Name: getter.Name, Type: getter.Result}
					}
					recv := l.expr(p.Expression)
					if recv == nil {
						return nil
					}
					if recv.Type.Kind == hir.Optional {
						recv = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: recv.Type.Args[0], X: recv}
					}
					return &hir.Expr{Kind: hir.VirtualCall, Node: l.node(n), X: recv, Name: getter.Name, Type: getter.Result}
				}
			}
		}
	}
	if x, handled := l.unionFieldAccess(n); handled {
		return x
	}
	f, hasField := l.fieldOf(sym)
	if sym != nil && hasField {
		if f.Static {
			owner := l.classOf(sym.Parent)
			if p.Expression.Kind == ast.KindThisKeyword {
				owner = l.class
				if l.staticThis != nil {
					owner = l.staticThis
				}
			}
			if owner != nil {
				return &hir.Expr{Kind: hir.StaticGet, Node: l.node(n), Owner: owner.Name, Name: f.Name, Type: f.Type}
			}
		}
		if p.Expression.Kind == ast.KindThisKeyword {
			return &hir.Expr{Kind: hir.FieldGet, Node: l.node(n), Name: f.Name, Type: f.Type, X: l.this(l.class)}
		}
		if p.Expression.Kind == ast.KindSuperKeyword {
			l.diagf(n, "unsupported-expr", "super field access is not lowered")
			return nil
		}
		oldHint := l.hint
		l.hint = hir.Type{}
		recv := l.expr(p.Expression)
		l.hint = oldHint
		if recv == nil {
			return nil
		}
		if recv.Type.Kind == hir.Optional {
			recv = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: recv.Type.Args[0], X: recv}
		}
		// The receiver's lowered class owns the field's type: the checker's
		// property symbol may belong to a structural view of it.
		if recv.Type.Kind == hir.ClassRef {
			for c := l.classByName(recv.Type.Name); c != nil; c = l.classByName(c.Super) {
				for _, cf := range c.Fields {
					if cf.Name == f.Name && !cf.Static {
						f = cf
					}
				}
			}
		}
		return &hir.Expr{Kind: hir.FieldGet, Node: l.node(n), Name: f.Name, Type: f.Type, X: recv}
	}
	// A static field of a lowered class: ClassName.member.
	if p.Expression != nil && p.Expression.Kind == ast.KindIdentifier {
		if cls := l.resolve(p.Expression); cls != nil {
			if c, ok := l.classes[cls]; ok && c != l.class {
				for _, f := range c.Fields {
					if f.Static && f.Name == n.Name().Text() {
						return &hir.Expr{Kind: hir.StaticGet, Node: l.node(n), Owner: c.Name, Name: f.Name, Type: f.Type}
					}
				}
			}
		}
	}
	// Resolve fields through the receiver's HIR schema when transient checker
	// property symbols do not match the declaration registry.
	outputHint := l.hint
	l.hint = hir.Type{}
	recv := l.expr(p.Expression)
	l.hint = outputHint
	if recv == nil {
		return nil
	}
	base := recv.Type
	if base.Kind == hir.Optional {
		base = base.Args[0]
	}
	if base.Kind == hir.Dynamic {
		if recv.Type.Kind == hir.Optional {
			recv = &hir.Expr{Kind: hir.Narrow, Type: base, X: recv}
		}
		return l.rtOp("dynamic.get", recv, hir.T(hir.Dynamic), hir.L(hir.T(hir.String), n.Name().Text()))
	}
	if recv.Type.Kind == hir.Optional && (base.Kind == hir.Array || base.Kind == hir.OrderedMap || base.Kind == hir.OrderedSet || base.Kind == hir.String) {
		recv = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: base, X: recv}
	}
	if base.Kind == hir.ClassRef {
		for c := l.classByName(base.Name); c != nil; c = l.classByName(c.Super) {
			for _, f := range c.Fields {
				if f.Name == n.Name().Text() && !f.Static {
					if recv.Type.Kind == hir.Optional {
						recv = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: base, X: recv}
					}
					return &hir.Expr{Kind: hir.FieldGet, Node: l.node(n), Name: f.Name, Type: f.Type, X: recv}
				}
			}
		}
	}
	switch n.Name().Text() {
	case "index":
		if l.isMatchArrayType(l.ck.GetTypeAtLocation(p.Expression)) {
			return l.rtOp("array.matchIndex", recv, hir.T(hir.I32))
		}
	case "length":
		switch recv.Type.Kind {
		case hir.String:
			return l.rtOp("string.length", recv, hir.T(hir.I32))
		case hir.Array:
			return l.rtOp("array.length", recv, hir.T(hir.I32))
		}
	case "size":
		switch recv.Type.Kind {
		case hir.OrderedSet:
			return l.rtOp("set.size", recv, hir.T(hir.I32))
		case hir.OrderedMap:
			return l.rtOp("map.size", recv, hir.T(hir.I32))
		}
	case "constructor":
		// x.constructor is the run-time class; compared with a class value or
		// asked for its name. Erasing to the object root preserves the concrete
		// translated instance's descriptor, so it uses the same HIR operation.
		if recv.Type.Kind == hir.ClassRef || recv.Type.Kind == hir.InterfaceRef {
			return l.rtOp("object.classOf", recv, hir.T(hir.ClassValue))
		}
	case "name":
		if recv.Type.Kind == hir.ClassValue {
			return l.rtOp("classvalue.name", recv, hir.T(hir.String))
		}
	case "lastIndex":
		if recv.Type.Kind == hir.RegExp {
			return l.rtOp("regexp.lastIndex", recv, hir.T(hir.I32))
		}
	case "source":
		if recv.Type.Kind == hir.RegExp {
			return l.rtOp("regexp.source", recv, hir.T(hir.String))
		}
	}
	// A namespace member that names an exported class is a class value.
	if p.Expression != nil && p.Expression.Kind == ast.KindIdentifier {
		if ns := l.resolve(p.Expression); ns != nil {
			if mod := l.fileOfSymbol(ns); mod != nil {
				if c := l.classesByName[mod.FileName()+" "+n.Name().Text()]; c != nil {
					if x, ok := l.classValueRef(n); ok {
						return x
					}
				}
			}
		}
	}
	// A record member with a literal name reads the map.
	if recv.Type.Kind == hir.OrderedMap && n.Name() != nil {
		key := n.Name().Text()
		opt := l.mapRead(recv, hir.L(hir.T(hir.String), key))
		if opt.Type.Equal(recv.Type.Args[1]) {
			return opt
		}
		return &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: recv.Type.Args[1], X: opt}
	}
	// Statics and class values through a namespace alias (Ns.member).
	if p.Expression != nil && p.Expression.Kind == ast.KindIdentifier {
		if ns := l.resolve(p.Expression); ns != nil {
			if x, ok := l.classValueRef(n); ok {
				return x
			}
			// A static member of a class in another module resolved through
			// the namespace: the existing static path below handles it when
			// the alias resolves to the class itself.
			_ = ns
		}
	}
	l.diagf(n, "unsupported-expr", "property %s is not lowered", n.Name().Text())
	return nil
}

// call lowers method calls: lowered class methods (virtual and super) and
// the library operations on strings, numbers and collections.
// isGlobalObjectExpr matches the `Object` global (its members are handled by
// objectStatic, never as a receiver).
func isGlobalObjectExpr(e *ast.Node) bool {
	return e != nil && e.Kind == ast.KindIdentifier && e.Text() == "Object"
}

func (l *lowerer) call(n *ast.Node) *hir.Expr {
	if x, handled := l.boundMethodValue(n); handled {
		return x
	}
	if x, handled := l.mathCeilCall(n); handled {
		return x
	}
	if x, handled := l.numberIsIntegerCall(n); handled {
		return x
	}
	if x, handled := l.json5Call(n); handled {
		return x
	}
	if x, handled := l.jsonCall(n); handled {
		return x
	}
	if x, handled := l.xmlParserCall(n); handled {
		return x
	}
	if x, handled := l.promiseStatic(n); handled {
		return x
	}
	if x, ok := l.generatorNextCall(n); ok {
		return x
	}
	if x, ok := l.testRuntimeCall(n); ok {
		return x
	}
	if x, ok := l.cryptoHashCall(n); ok {
		return x
	}
	callee := n.Expression()
	if callee == nil {
		l.diagf(n, "unsupported-call", "call without a callee")
		return nil
	}
	inline := callee
	for inline.Kind == ast.KindParenthesizedExpression {
		inline = inline.Expression()
	}
	if inline.Kind == ast.KindArrowFunction {
		l.serial++
		if lf := l.liftLocalFn("immediate_"+itoa(l.serial), inline); lf != nil {
			return l.localFnCall(n, lf, inline)
		}
		return nil
	}
	if callee.Kind == ast.KindIdentifier {
		// Module-level functions and lifted local functions.
		name := callee.Text()
		if t, ok := l.lookup(name); ok && l.isCallableValueType(t) {
			if t.Name == thunkInterfaceName {
				x, _ := l.thunkCall(n, callee)
				return x
			}
			return l.functionValueCall(n, callee)
		}
		if lf, ok := l.localFns[name]; ok {
			return l.localFnCall(n, lf, callee)
		}
		if node, ok := l.pendingFns[name]; ok && l.lookupPendingAllowed() {
			delete(l.pendingFns, name)
			if lf := l.liftLocalFn(name, node); lf != nil {
				return l.localFnCall(n, lf, callee)
			}
		}
		if _, isLocal := l.lookup(name); !isLocal {
			if sym := l.resolve(callee); sym != nil {
				if f := l.fileOfSymbol(sym); f != nil {
					if ref, ok := l.funcsBy[f.FileName()+" "+sym.Name]; ok {
						if check := l.moduleCallableCall(n, callee, hir.L(hir.T(hir.Bool), true)); check.Kind == hir.Seq {
							l.pendStmt(check.Stmt)
						}
						args, ok2 := l.callArgsStatic(n, n.Arguments(), ref)
						if !ok2 {
							return nil
						}
						return &hir.Expr{Kind: hir.DirectCall, Node: l.node(n), Owner: ref.owner, Name: ref.method,
							Type: l.callbackResultType(ref), Args: args}
					}
				}
			}
		}
	}
	if x, ok := l.thunkCall(n, callee); ok {
		return x
	}
	if l.unprunedFeatures && callee.Kind == ast.KindPropertyAccessExpression {
		if field, ok := l.fieldOf(l.resolve(callee)); ok && l.callableMethod(field.Type) != nil && field.Type.Name != thunkInterfaceName {
			return l.functionValueCall(n, callee)
		}
	}
	if callee.Kind == ast.KindPropertyAccessExpression {
		p := callee.AsPropertyAccessExpression()
		name := callee.Name().Text()
		if x, handled := l.lspCall(n, p.Expression, name); handled {
			return x
		}
		if p.Expression.Kind == ast.KindIdentifier && p.Expression.Text() == "Math" && (name == "min" || name == "max") {
			sym := l.resolve(p.Expression)
			file := l.fileOfSymbol(sym)
			if file != nil && l.prog.prog.IsSourceFileDefaultLibrary(file.Path()) {
				args := n.Arguments()
				spread := false
				for _, arg := range args {
					spread = spread || arg.Kind == ast.KindSpreadElement
				}
				if len(args) > 0 && len(args) != 2 && !spread {
					// Save all arguments before reducing: calls are evaluated exactly once,
					// left to right, and integral proofs can still use the binary path.
					values := make([]*hir.Expr, 0, len(args))
					for _, arg := range args {
						v := l.expr(arg)
						if v == nil {
							return nil
						}
						if !numberType(v.Type) {
							l.diagf(arg, "unsupported-call", "Math.%s requires numeric operands", name)
							return nil
						}
						values = append(values, l.tempInit(arg, v.Type, v))
					}
					result := values[0]
					for _, v := range values[1:] {
						result = &hir.Expr{Kind: hir.NumericMinMax, Node: l.node(n), Op: name, Type: hir.T(hir.Number), X: result, Y: v}
					}
					return result
				}
				if len(args) != 2 || args[0].Kind == ast.KindSpreadElement || args[1].Kind == ast.KindSpreadElement {
					// Materialize in source order, including snapshots of spreads.
					typ := hir.T(hir.Array, hir.T(hir.Number))
					arr := l.tempVar(n, typ)
					for _, arg := range args {
						if arg.Kind == ast.KindSpreadElement {
							v := l.expr(arg.Expression())
							if v == nil {
								return nil
							}
							if v.Type.Kind != hir.Array || !numberType(v.Type.Args[0]) {
								l.diagf(arg, "unsupported-call", "Math.%s spread requires a numeric array", name)
								return nil
							}
							arr = l.tempInit(arg, typ, l.rtOp("array.concat", arr, typ, v))
						} else {
							v := l.expr(arg)
							if v == nil {
								return nil
							}
							if !numberType(v.Type) {
								l.diagf(arg, "unsupported-call", "Math.%s requires numeric operands", name)
								return nil
							}
							l.pendStmt(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(arg), X: l.rtOp("array.push", arr, hir.T(hir.I32), l.coerce(v, hir.T(hir.Number)))})
						}
					}
					return &hir.Expr{Kind: hir.NumericMinMax, Node: l.node(n), Op: name, Type: hir.T(hir.Number), X: arr}
				}
				x, y := l.expr(args[0]), l.expr(args[1])
				if x == nil || y == nil {
					return nil
				}
				return &hir.Expr{Kind: hir.NumericMinMax, Node: l.node(n), Op: name, Type: hir.T(hir.Number), X: x, Y: y}
			}
		}
		// Array higher-order calls inline into loops before anything else.
		if p.Expression != nil && (name == "map" || name == "filter" || name == "some" || name == "every" || name == "reduce" || name == "forEach" || name == "find" || name == "findIndex" || name == "flatMap") && !isGlobalObjectExpr(p.Expression) {
			outputHint := l.hint
			l.hint = hir.Type{}
			recvX := l.expr(p.Expression)
			l.hint = outputHint
			if recvX != nil && recvX.Type.Kind == hir.Optional && recvX.Type.Args[0].Kind == hir.Array && ast.IsOptionalChain(n) {
				return l.withLocal(p.Expression, recvX, func() *hir.Expr { return l.optionalChain(n) })
			}
			if recvX != nil && recvX.Type.Kind == hir.Optional && recvX.Type.Args[0].Kind == hir.Array {
				// An index-signature read the checker types as present: a
				// checked narrow raises where JavaScript would throw a TypeError.
				recvX = l.presentValue(p.Expression, recvX, hir.Type{})
			}
			if recvX != nil && recvX.Type.Kind == hir.Array {
				if x, ok := l.hofCall(n, name, recvX, n.Arguments()); ok {
					return x
				}
			}

		}
		// Object.keys and friends (no lowered class is ever named Object).
		if isGlobalObjectExpr(p.Expression) {
			if x, ok := l.objectStatic(n, name); ok {
				return x
			}
		}
		if l.isGlobalArrayExpr(p.Expression) {
			if x, ok := l.arrayStatic(n, name); ok {
				return x
			}
		}
		if name == "hasOwnProperty" && l.librarySymbol(l.resolve(callee)) {
			before := len(l.diags)
			typ := l.mapCheckerType(p.Expression, l.ck.GetTypeAtLocation(p.Expression))
			l.diags = l.diags[:before]
			if typ.Kind == hir.ClassRef && l.isRuleConfig(typ.Name) {
				if len(n.Arguments()) != 1 {
					l.diagf(n, "unsupported-call", "config hasOwnProperty needs one string key")
					return nil
				}
				recv := l.expr(p.Expression)
				if recv == nil {
					return nil
				}
				recv = l.tempInit(n, typ, recv)
				key := l.expr(n.Arguments()[0])
				if recv == nil || key == nil {
					return nil
				}
				if key.Type.Kind != hir.String {
					l.diagf(n, "unsupported-call", "config hasOwnProperty key must be a string")
					return nil
				}
				return l.rtOp("object.hasOwn", recv, hir.T(hir.Bool), key)
			}
		}

		if p.Expression.Kind == ast.KindSuperKeyword {
			hm := l.methodOf(l.resolve(callee))
			if hm == nil {
				l.diagf(n, "unsupported-call", "super call to %s is not a lowered method", name)
				return nil
			}
			args, ok := l.callArgs(n, n.Arguments(), hm.Params)
			if !ok {
				return nil
			}
			return &hir.Expr{Kind: hir.SuperCall, Node: l.node(n), Name: hm.Name, Type: hm.Result, Args: args}
		}
		if p.Expression != nil && p.Expression.Kind == ast.KindIdentifier {
			if cls := l.classOf(l.resolve(p.Expression)); cls != nil {
				for _, m := range cls.Methods {
					if m.Name != name {
						continue
					}
					if !m.Static || m.Name == "class_constructor" {
						l.diagf(n, "unsupported-call", "method %s of %s is not static", name, cls.Name)
						return nil
					}
					args, ok := l.callArgs(n, n.Arguments(), m.Params)
					if !ok {
						return nil
					}
					return &hir.Expr{Kind: hir.DirectCall, Node: l.node(n), Owner: cls.Name, Name: name, Type: m.Result, Args: args}
				}
			}
		}
		if hm := l.methodOf(l.resolve(callee)); hm != nil && hm.Name != "class_constructor" {
			if hm.Static {
				owner := l.class
				if l.staticThis != nil {
					owner = l.staticThis
				}
				if p.Expression.Kind != ast.KindThisKeyword {
					owner = l.classOf(l.resolve(p.Expression))
				}
				if owner == nil {
					l.diagf(n, "unsupported-call", "unresolved static method owner")
					return nil
				}
				args, ok := l.callArgsMethod(n, n.Arguments(), hm, 0)
				if !ok {
					return nil
				}
				return &hir.Expr{Kind: hir.DirectCall, Node: l.node(n), Owner: owner.Name, Name: hm.Name, Type: hm.Result, Args: args}
			}
			recv := l.callReceiverExpr(p.Expression)
			if recv == nil {
				return nil
			}
			if recv.Type.Kind == hir.Optional && recv.Type.Args[0].IsRef() {
				// The checker typed the receiver present (`if (map[k]) map[k].f()`).
				recv = &hir.Expr{Kind: hir.Narrow, Node: l.node(p.Expression), Type: recv.Type.Args[0], X: recv}
			}
			// In unpruned tests, a generic array may actually contain another
			// implementation of its erased constraint. Dispatch common methods
			// through that constraint instead of asserting a nominal element cast.
			erasedReceiver := false
			if l.integerOptions.TrapOnFailure && recv.Kind == hir.IndexGet && recv.X != nil && recv.X.Kind == hir.Narrow && recv.X.X != nil && recv.X.X.Kind == hir.VirtualCall && recv.X.X.Type.Kind == hir.Array && recv.X.X.Type.Args[0].Kind == hir.InterfaceRef {
				if common := l.interfaceMethod(recv.X.X.Type.Args[0].Name, name); common != nil {
					recv = &hir.Expr{Kind: hir.IndexGet, Node: recv.Node, Type: recv.X.X.Type.Args[0], X: recv.X.X, Y: recv.Y}
					hm = common
					erasedReceiver = true
				}
			}
			// Ordinary calls must use the erased virtual slot. The specialized
			// implementation name is reserved for its bridge and super calls.
			slot := hm
			if original, _, specialized := strings.Cut(hm.Name, "_instantiated_"); specialized && !l.ownSpecialized(recv.Type, hm, original) {
				for c := l.classesByQualifiedName(recv.Type.Name); c != nil; c = l.classesByQualifiedName(c.Super) {
					if m := l.methodsBy[c.Name+"."+original]; m != nil && m.Name == original {
						slot = m
						break
					}
					for _, m := range c.Methods {
						if m.Name == original {
							slot = m
							break
						}
					}
					if slot != hm {
						break
					}
				}
				if slot == hm && recv.Type.Kind == hir.InterfaceRef {
					if actual := l.interfaceMethod(recv.Type.Name, original); actual != nil {
						slot = actual
					}
				}
				if slot == hm {
					l.diagf(n, "unsupported-generic-dispatch", "erased virtual slot %s is unavailable", original)
					return nil
				}
			}
			// The receiver's erased interface owns the calling convention. A
			// checker symbol can name a shorter constituent implementation,
			// while a union slot includes another member's optional tail.
			if recv.Type.Kind == hir.InterfaceRef {
				name := slot.Name
				if original, _, specialized := strings.Cut(name, "_instantiated_"); specialized {
					name = original
				}
				if actual := l.interfaceMethod(recv.Type.Name, name); actual != nil {
					slot = actual
				}
			}
			if slot.Result.Kind == hir.Void && recv.Type.Kind == hir.InterfaceRef && l.hint.Kind != "" && l.hint.Kind != hir.Void {
				// `rules[key] = rule.getConfig()` through a void-declared
				// interface slot: the implementations' value slot carries
				// the object JavaScript returns.
				if value := l.interfaceMethod(recv.Type.Name, slot.Name+"_value"); value != nil {
					slot = value
				}
			} else if slot.Result.Kind == hir.Void && hm.Result.IsRef() {
				for c := l.classesByQualifiedName(recv.Type.Name); c != nil; c = l.classesByQualifiedName(c.Super) {
					found := false
					for _, m := range c.Methods {
						if m.Name == slot.Name+"_value" {
							slot = m
							found = true
							break
						}
					}
					if found {
						break
					}
				}
			}
			recv = l.callReceiver(n, recv, slot.Params)
			args, ok := l.callArgs(n, n.Arguments(), slot.Params)
			if !ok {
				return nil
			}
			call := &hir.Expr{Kind: hir.VirtualCall, Node: l.node(n), Name: slot.Name, Type: slot.Result, X: recv, Args: args}
			if erasedReceiver {
				if l.erasedCalls == nil {
					l.erasedCalls = map[*hir.Expr]bool{}
				}
				l.erasedCalls[call] = true
			}
			if !slot.Result.Equal(hm.Result) && hm.Result.Kind != hir.Void && !erasedReceiver {
				return &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: hm.Result, X: call}
			}
			return call
		}
		// A receiver of a vendored but not-lowered class goes through a cast
		// view interface grown for exactly this member.
		if recvCast, ok := l.viewCast(p.Expression, name); ok {
			if l.methodsBy[recvCast.Type.Name+"."+name] == nil {
				l.diagf(n, "unsupported-call", "method %s on view %s has no lowered signature", name, recvCast.Type.Name)
				return nil
			}
			recvCast = l.callReceiver(n, recvCast, l.methodsBy[recvCast.Type.Name+"."+name].Params)
			args, ok2 := l.callArgsMethod(n, n.Arguments(), l.methodsBy[recvCast.Type.Name+"."+name], 0)
			if !ok2 {
				return nil
			}
			return &hir.Expr{Kind: hir.VirtualCall, Node: l.node(n), Name: name,
				Type: l.methodsBy[recvCast.Type.Name+"."+name].Result, X: recvCast, Args: args}
		}
		// The call's result context is not the receiver's construction
		// context (e.g. Array<T>[] .flat() produces Array<T>).
		outputHint := l.hint
		l.hint = hir.Type{}
		recv := l.callReceiverExpr(p.Expression)
		l.hint = outputHint
		if recv == nil {
			return nil
		}
		if recv.Type.Kind == hir.Optional {
			recv = &hir.Expr{Kind: hir.Narrow, Node: l.node(p.Expression), Type: recv.Type.Args[0], X: recv}
		}
		var method *hir.Method
		if recv.Type.Kind == hir.InterfaceRef {
			for _, iface := range l.out.Interfaces {
				if iface.Name == recv.Type.Name {
					for _, m := range iface.Methods {
						if m.Name == name {
							method = m
							break
						}
					}
				}
			}
		}
		if recv.Type.Kind == hir.ClassRef {
			for owner := recv.Type.Name; owner != ""; {
				var c *hir.Class
				for _, candidate := range l.out.Classes {
					if candidate.Name == owner {
						c = candidate
						break
					}
				}
				if c == nil {
					break
				}
				for _, m := range c.Methods {
					if m.Name == name {
						method = m
						break
					}
				}
				if method != nil {
					break
				}
				owner = c.Super
			}
		}
		if method != nil {
			recv = l.callReceiver(n, recv, method.Params)
			args, ok := l.callArgsMethod(n, n.Arguments(), method, 0)
			if !ok {
				return nil
			}
			return &hir.Expr{Kind: hir.VirtualCall, Node: l.node(n), Type: method.Result, Name: name, X: recv, Args: args}
		}
		if recv.Type.Kind == hir.InterfaceRef || l.unprunedFeatures && recv.Type.Kind == hir.Dynamic {
			if view, m, ok := l.unionViewFor(p.Expression, name); ok {
				recv = l.callReceiver(n, recv, m.Params)
				args, ok := l.callArgsMethod(n, n.Arguments(), m, 0)
				if !ok {
					return nil
				}
				l.diagf(n, "note-union-view", "%s is common to the receiver's union classes but not to %s", name, recv.Type.Name)
				cast := &hir.Expr{Kind: hir.Cast, Node: l.node(n), Type: view, X: recv}
				if recv.Type.Kind == hir.Dynamic {
					cast = l.rtOp("dynamic.classView", recv, view)
				}
				return &hir.Expr{Kind: hir.VirtualCall, Node: l.node(n), Type: m.Result, Name: name, X: cast, Args: args}
			}
		}
		x, handled := l.libraryCall(n, name, recv)
		if x == nil && !handled && l.unprunedFeatures && len(n.Arguments()) == 0 && (recv.Type.Kind == hir.Dynamic || recv.Type.Kind == hir.ClassRef || recv.Type.Kind == hir.InterfaceRef) {
			for _, c := range l.out.Classes {
				if c.Structural {
					continue
				}
				if m := l.unionMethods(hir.Ref(c.Name))[name]; m != nil && len(m.Params) == 0 {
					return l.rtOp("dynamic.call0", l.coerce(recv, hir.T(hir.Dynamic)), hir.T(hir.Dynamic), hir.L(hir.T(hir.String), name))
				}
			}
		}
		if x == nil && !handled {
			l.diagf(n, "unsupported-call", "method %s on %s is not lowered", name, recv.Type.Kind)
		}
		return x
	}
	if x, ok := l.globalCall(n, callee); ok {
		return x
	}
	l.diagf(n, "unsupported-call", "call to %s is not lowered", callee.Kind.String())
	return nil
}

func (l *lowerer) libraryCall(n *ast.Node, name string, recv *hir.Expr) (*hir.Expr, bool) {
	args := n.Arguments()
	one := func() *hir.Expr {
		if len(args) != 1 {
			return nil
		}
		return l.presentValue(args[0], l.expr(args[0]), hir.Type{})
	}
	two := func() (*hir.Expr, *hir.Expr) {
		if len(args) != 2 {
			return nil, nil
		}
		return l.expr(args[0]), l.expr(args[1])
	}
	i32, str, boolT := hir.T(hir.I32), hir.T(hir.String), hir.T(hir.Bool)
	switch recv.Type.Kind {
	case hir.String:
		switch name {
		case "repeat":
			if len(args) > 1 {
				l.diagf(n, "unsupported-call", "string.repeat accepts at most one count")
				return nil, true
			}
			count := hir.L(hir.T(hir.Number), 0)
			if len(args) == 1 {
				// Count lowering may enqueue statements; the receiver must
				// already have been evaluated, in JavaScript source order.
				recv = l.tempInit(n, recv.Type, recv)
				count = l.expr(args[0])
			}
			if count == nil {
				return nil, true
			}
			if !numberType(count.Type) {
				l.diagf(n, "unsupported-call", "string.repeat requires a numeric count")
				return nil, true
			}
			return l.rtOp("string.repeat", recv, str, l.coerce(count, hir.T(hir.Number))), true
		case "padStart", "padEnd":
			if len(args) > 2 {
				l.diagf(n, "unsupported-call", "string.%s accepts at most two arguments", name)
				return nil, true
			}
			recv = l.tempInit(n, recv.Type, recv)
			count := hir.L(hir.T(hir.Number), 0)
			if len(args) > 0 {
				count = l.expr(args[0])
			}
			if count == nil {
				return nil, true
			}
			if !numberType(count.Type) {
				l.diagf(n, "unsupported-call", "string.%s requires a numeric target length", name)
				return nil, true
			}
			count = l.tempInit(n, hir.T(hir.Number), l.coerce(count, hir.T(hir.Number)))
			fill := hir.L(str, " ")
			if len(args) > 1 {
				fill = l.expr(args[1])
			}
			if fill == nil {
				return nil, true
			}
			if fill.Type.Kind != hir.String {
				l.diagf(n, "unsupported-call", "string.%s requires a string fill value", name)
				return nil, true
			}
			if name == "padEnd" {
				// s.padEnd(n, f) === s + "".padStart(n - s.length, f): both
				// repeat f and truncate it to the missing length (none if <= 0).
				missing := &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: "-", Type: hir.T(hir.Number), X: count, Y: l.coerce(l.rtOp("string.length", recv, hir.T(hir.I32)), hir.T(hir.Number))}
				return l.rtOp("string.concat", recv, str, l.rtOp("string.padStart", hir.L(str, ""), str, missing, fill)), true
			}
			return l.rtOp("string.padStart", recv, str, count, fill), true
		case "includes":
			if len(args) != 1 {
				l.diagf(n, "unsupported-call", "string.includes currently requires one search string")
				return nil, true
			}
			search := l.expr(args[0])
			if search == nil {
				return nil, true
			}
			if search.Type.Kind != hir.String {
				l.diagf(n, "unsupported-call", "string.includes requires a string search value")
				return nil, true
			}
			index := l.rtOp("string.indexOf", recv, i32, search)
			return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Type: boolT, Op: ">=", X: index, Y: hir.L(hir.T(hir.Number), float64(0))}, true
		case "charAt":
			return l.rtOp("string.charAt", recv, str, one()), true
		case "charCodeAt":
			return l.rtOp("string.charCodeAt", recv, i32, one()), true
		case "slice":
			if len(args) > 2 {
				return nil, false
			}
			recv = l.tempInit(n, recv.Type, recv)
			start := hir.L(hir.T(hir.Number), 0)
			if len(args) > 0 {
				start = l.expr(args[0])
			}
			end := l.rtOp("string.length", recv, i32)
			if len(args) > 1 {
				end = l.expr(args[1])
			}
			if start == nil || end == nil {
				return nil, true
			}
			return l.rtOp("string.slice", recv, str, start, end), true
		case "substring":
			if len(args) == 1 {
				recv = l.tempInit(n, recv.Type, recv)
				return l.rtOp("string.substring", recv, str, l.expr(args[0]), l.rtOp("string.length", recv, i32)), true
			}
			a, b := two()
			return l.rtOp("string.substring", recv, str, a, b), true
		case "lastIndexOf":
			if len(args) != 1 {
				return nil, false
			}
			return l.stringLastIndexOf(n, recv, args[0]), true
		case "substr":
			if len(args) == 1 {
				recv = l.tempInit(n, recv.Type, recv)
				return l.rtOp("string.substr", recv, str, l.expr(args[0]), l.rtOp("string.length", recv, i32)), true
			}
			a, b := two()
			return l.rtOp("string.substr", recv, str, a, b), true
		case "trim", "trimStart", "trimEnd":
			return l.rtOp("string."+name, recv, str), true
		// Locale arguments are intentionally unsupported: core uses the
		// locale-independent default Unicode case mapping.
		case "toUpperCase", "toLocaleUpperCase":
			if name == "toLocaleUpperCase" && len(args) != 0 {
				l.diagf(n, "unsupported-call", "explicit locale case mapping is not lowered")
				return nil, true
			}
			return l.rtOp("string.toUpperCase", recv, str), true
		case "match":
			if len(args) != 1 {
				return nil, false
			}
			// The regexp becomes the target receiver; evaluate the JS string
			// receiver first, including any effects before pattern construction.
			recv = l.tempInit(n, recv.Type, recv)
			pattern := one()
			if pattern == nil {
				return nil, true
			}
			if pattern.Type.Kind == hir.String {
				pattern = &hir.Expr{Kind: hir.New, Type: hir.T(hir.RegExp), Node: l.node(n), Args: []*hir.Expr{pattern, hir.L(str, "")}}
			}
			if pattern.Type.Kind != hir.RegExp {
				l.diagf(n, "unsupported-regex", "match argument is not lowered: expected RegExp or string")
				return nil, true
			}
			if pattern.Kind == hir.New && len(pattern.Args) > 1 && pattern.Args[1].Kind == hir.Lit {
				if flags, ok := pattern.Args[1].Value.(string); ok && strings.Trim(flags, "ig") != "" {
					l.diagf(n, "unsupported-regex", "match flags %q are not lowered: only i and g are supported", flags)
					return nil, true
				}
			}
			if isConditionOnly(n) {
				return l.rtOp("regexp.match_test", pattern, boolT, recv), true
			}
			return l.rtOp("string.match", recv, hir.T(hir.Optional, hir.T(hir.Array, str)), pattern), true
		case "concat":
			return l.rtOp("string.concat", recv, str, one()), true
		case "replace", "replaceAll":
			return l.replaceCall(n, recv, args), true
		case "startsWith":
			return l.rtOp("string.startsWith", recv, boolT, one()), true
		case "endsWith":
			return l.rtOp("string.endsWith", recv, boolT, one()), true
		case "indexOf":
			if len(args) == 2 {
				return l.stringIndexOfFrom(n, recv, args), true
			}
			if len(args) != 1 {
				l.diagf(n, "unsupported-call", "string.indexOf requires a search string and an optional numeric start position")
				return nil, true
			}
			return l.rtOp("string.indexOf", recv, i32, one()), true
		case "toLowerCase", "toLocaleLowerCase":
			if name == "toLocaleLowerCase" && len(args) != 0 {
				l.diagf(n, "unsupported-call", "explicit locale case mapping is not lowered")
				return nil, true
			}
			return l.rtOp("string.toLowerCase", recv, str), true
		case "split":
			// Keep the existing literal/string ABI and default output unchanged.
			if len(args) == 1 && l.ck.GetTypeAtLocation(args[0]).IsStringLike() {
				return l.rtOp("string.split", recv, hir.T(hir.Array, str), one()), true
			}
			if len(args) < 1 || len(args) > 2 {
				l.diagf(n, "unsupported-call", "string.split requires a typed separator and optional numeric limit")
				return nil, true
			}
			recv = l.tempInit(n, recv.Type, recv)
			pattern := l.presentValue(args[0], l.expr(args[0]), hir.Type{})
			if pattern == nil {
				return nil, true
			}
			if len(args) == 2 {
				pattern = l.tempInit(n, pattern.Type, pattern)
			}
			if pattern.Type.Kind == hir.RegExp {
				limit := hir.L(hir.T(hir.Number), float64(4294967295))
				if len(args) == 2 {
					limit = l.expr(args[1])
					if limit == nil {
						return nil, true
					}
					if limit.Type.Kind != hir.Number && limit.Type.Kind != hir.I32 && limit.Type.Kind != hir.I64 {
						l.diagf(n, "unsupported-call", "regexp split limit must be a number")
						return nil, true
					}
					limit = l.coerce(limit, hir.T(hir.Number))
				}
				return l.rtOp("string.splitRegex", recv, hir.T(hir.Array, str), pattern, limit), true
			}
			if pattern.Type.Kind != hir.String || len(args) != 1 {
				l.diagf(n, "unsupported-call", "string.split separator/limit type is not lowered")
				return nil, true
			}
			return l.rtOp("string.split", recv, hir.T(hir.Array, str), pattern), true
		case "toString":
			return recv, true
		}
	case hir.Number:
		if name == "toString" {
			if len(args) != 0 {
				l.diagf(n, "unsupported-call", "number.toString arguments are not lowered")
				return nil, true
			}
			return l.rtOp("number.toString", recv, str), true
		}
	case hir.RegExp:
		input := func() *hir.Expr {
			if !l.unprunedFeatures {
				return one()
			}
			if len(args) != 1 {
				return nil
			}
			x := l.observedArrayIndex(l.expr(args[0]))
			if x == nil {
				return nil
			}
			return l.primitiveString(args[0], x)
		}
		switch name {
		case "test":
			return l.rtOp("regexp.test", recv, boolT, input()), true
		case "exec":
			// Discarded captures retain the pre-exec test ABI.
			if isConditionOnly(n) {
				l.diagf(n, "note-exec-as-test", "exec read only for truthiness lowered as test")
				return l.rtOp("regexp.test", recv, boolT, input()), true
			}
			if len(args) == 1 {
				return l.rtOp("regexp.exec", recv, hir.T(hir.Optional, hir.T(hir.Array, str)), input()), true
			}
		case "toString":
			if len(args) == 0 {
				return l.rtOp("regexp.toString", recv, str), true
			}
		}
	case hir.Dynamic:
		if l.unprunedFeatures && name == "toString" {
			if len(args) != 0 {
				l.diagf(n, "unsupported-call", "dynamic.toString arguments are not lowered")
				return nil, true
			}
			// Method conversion accepts numeric and boolean primitives too.
			// Unlike String(value), a nullish method receiver must refuse.
			recv = l.tempInit(n, recv.Type, recv)
			l.pendStmt(&hir.Stmt{Kind: hir.If, Node: l.node(n), X: l.rtOp("dynamic.isNullish", recv, boolT), Body: hir.B(&hir.Stmt{Kind: hir.Trap, Node: l.node(n), Name: l.trapLocation(n)})})
			return l.rtOp("dynamic.toString", recv, str), true
		}
		if name == "forEach" && l.pinnedTestRows(n) {
			array := hir.T(hir.Array, hir.T(hir.Dynamic))
			return l.denseCallbackLoop(n, name, l.rtOp("dynamic.asRef", recv, array), args), true
		}
		// A string method on a tagged value reads the box's string; any other
		// tag fails loudly where JavaScript raises a TypeError (boxed graphs
		// carry no functions).
		if x, ok := l.libraryCall(n, name, l.rtOp("dynamic.asString", recv, str)); x != nil {
			l.diagf(n, "note-dynamic-string", "string method on a dynamic value reads the boxed string")
			return x, ok
		}
	case hir.Array:
		switch name {
		case "fill":
			if len(args) != 1 {
				return nil, false
			}
			return l.fillArray(n, recv, args), true
		case "flat":
			return l.flatArray(n, recv, args), true
		case "reverse":
			if len(args) != 0 {
				return nil, false
			}
			return l.rtOp("array.reverse", recv, recv.Type), true
		case "push", "unshift":
			if name == "push" && len(args) == 1 && args[0].Kind == ast.KindSpreadElement {
				l.diagf(n, "note-spread-push", "push(...x) inlined into a loop")
				return l.spreadPush(n, recv, args[0]), true
			}
			if name == "push" && len(args) > 1 {
				// JavaScript evaluates every argument before appending any.
				recv = l.tempInit(n, recv.Type, recv)
				values := make([]*hir.Expr, len(args))
				for i, arg := range args {
					if arg.Kind == ast.KindSpreadElement {
						l.diagf(arg, "unsupported-call", "push with a spread among several arguments is not lowered")
						return nil, true
					}
					old := l.hint
					l.hint = recv.Type.Args[0]
					v := l.expr(arg)
					l.hint = old
					if v == nil {
						return nil, true
					}
					values[i] = l.tempInit(arg, recv.Type.Args[0], l.coerce(v, recv.Type.Args[0]))
				}
				for _, v := range values[:len(values)-1] {
					l.pendStmt(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("array.push", recv, i32, v)})
				}
				return l.rtOp("array.push", recv, i32, values[len(values)-1]), true
			}
			if len(args) != 1 {
				return nil, false
			}
			old := l.hint
			l.hint = recv.Type.Args[0]
			value := l.expr(args[0])
			l.hint = old
			if value == nil {
				return nil, true
			}
			return l.rtOp("array."+name, recv, i32, l.coerce(value, recv.Type.Args[0])), true
		case "length":
			return l.rtOp("array.length", recv, i32), true
		case "concat":
			return l.arrayConcat(n, recv, args), true
		case "slice":
			a := one()
			if a == nil {
				a, b := two()
				if a == nil {
					return l.rtOp("array.slice0", recv, recv.Type), true
				}
				return l.rtOp("array.slice2", recv, recv.Type, a, b), true
			}
			return l.rtOp("array.slice1", recv, recv.Type, a), true
		case "splice":
			if l.unprunedFeatures && len(args) > 3 {
				return l.spliceItems(n, recv, args), true
			}
			if len(args) < 1 || len(args) > 3 {
				return nil, false
			}
			lowered := make([]*hir.Expr, 0, len(args))
			for index, arg := range args {
				x := l.expr(arg)
				if x == nil {
					return nil, true
				}
				if l.unprunedFeatures && index == 2 {
					x = l.coerce(x, recv.Type.Args[0])
				}
				lowered = append(lowered, x)
			}
			return l.rtOp("array.splice"+itoa(len(args)), recv, recv.Type, lowered...), true
		case "pop", "shift":
			return l.rtOp("array."+name, recv, hir.T(hir.Optional, recv.Type.Args[0])), true
		case "indexOf":
			return l.rtOp("array.indexOf", recv, i32, one()), true
		case "lastIndexOf":
			return l.primitiveLastIndexOf(n, recv, args), true
		case "includes":
			x := one()
			if x != nil && x.Kind == hir.Cast && x.Type.Kind == hir.ClassRef && x.X != nil && x.X.Kind == hir.Local && x.X.Type.IsRef() {
				// `arr.includes(v as T)` compares identity: a value of another
				// class is simply absent, where the downcast itself would refuse.
				recv = l.tempInit(n, recv.Type, recv)
				test := &hir.Expr{Kind: hir.InstanceOf, Node: l.node(n), Type: boolT, X: x.X, Owner: x.Type.Name}
				return &hir.Expr{Kind: hir.Conditional, Node: l.node(n), Type: boolT, X: test, Y: l.rtOp("array.includes", recv, boolT, x), Z: hir.L(boolT, false)}, true
			}
			return l.rtOp("array.includes", recv, boolT, x), true
		case "join":
			sep := &hir.Expr{Kind: hir.Lit, Type: hir.T(hir.Optional, str)}
			if len(args) == 1 {
				sep = &hir.Expr{Kind: hir.Lit, Type: hir.T(hir.Optional, str), Value: nil}
				l.hint = hir.T(hir.Optional, str)
				x := l.expr(args[0])
				l.hint = hir.Type{}
				if x != nil {
					sep = x
				}
			}
			return l.rtOp("array.join", recv, str, sep), true
		}
	case hir.OrderedSet:
		switch name {
		case "has":
			return l.rtOp("set.has", recv, boolT, one()), true
		case "add":
			x := one()
			if x != nil && !x.Type.Equal(recv.Type.Args[0]) {
				x = l.coerce(x, recv.Type.Args[0])
			}
			return l.rtOp("set.add", recv, recv.Type, x), true
		case "size":
			return l.rtOp("set.size", recv, i32), true
		case "copy":
			return l.rtOp("set.copy", recv, recv.Type, one()), true
		}
	case hir.OrderedMap:
		switch name {
		case "get":
			return l.mapRead(recv, one()), true
		case "set":
			var a, b *hir.Expr
			if recv.Type.Args[1].Kind == hir.Optional && len(args) == 2 {
				a = l.expr(args[0])
				saved := l.hint
				l.hint = recv.Type.Args[1]
				b = l.expr(args[1])
				l.hint = saved
			} else {
				a, b = two()
			}
			return l.rtOp("map.set", recv, recv.Type, a, b), true
		case "has":
			return l.rtOp("map.has", recv, boolT, one()), true
		case "delete":
			return l.rtOp("map.delete", recv, boolT, one()), true
		case "size":
			return l.rtOp("map.size", recv, i32), true
		}
	}
	return l.syntaxLibraryCall(n, name, recv)
}

// Multi-argument array concat evaluates all argument expressions before reading
// receiver/argument elements. Save references, not snapshots, then copy them.
// Scalars, spread calls and incompatible element storage stay explicit refusals.
func (l *lowerer) concatArrays(n *ast.Node, recv *hir.Expr, args []*ast.Node) *hir.Expr {
	recv = l.tempInit(n.Expression().Expression(), recv.Type, recv)
	values := make([]*hir.Expr, 0, len(args))
	for _, arg := range args {
		if arg.Kind == ast.KindSpreadElement {
			l.diagf(arg, "unsupported-array", "concat spread arguments require a callable rest ABI")
			return nil
		}
		old := l.hint
		l.hint = recv.Type
		x := l.expr(arg)
		l.hint = old
		if x == nil {
			return nil
		}
		if !x.Type.Equal(recv.Type) {
			l.diagf(arg, "unsupported-array", "concat requires compatible array arguments, got %s", x.Type)
			return nil
		}
		values = append(values, l.tempInit(arg, x.Type, x))
	}
	if len(values) == 0 {
		return l.rtOp("array.slice0", recv, recv.Type)
	}
	result := recv
	for _, x := range values {
		result = l.rtOp("array.concat", result, recv.Type, x)
	}
	return result
}

// replaceCall lowers s.replace(pattern, with): a RegExp (literal or
// constructed) maps to the regex-aware replace; a single-character literal
// pattern with the global flag keeps the phase-1 string.replaceAll mapping.
func (l *lowerer) replaceCall(n *ast.Node, recv *hir.Expr, args []*ast.Node) *hir.Expr {
	if len(args) != 2 {
		l.diagf(n, "unsupported-regex", "replace needs a pattern and a replacement")
		return nil
	}
	if l.unprunedFeatures && (args[1].Kind == ast.KindArrowFunction || args[1].Kind == ast.KindFunctionExpression) {
		if x, handled := l.replaceCallbackCall(n, recv, args); handled {
			return x
		}
	}
	if (args[1].Kind == ast.KindStringLiteral || args[1].Kind == ast.KindNoSubstitutionTemplateLiteral) && strings.Contains(args[1].Text(), "$") {
		if l.unprunedFeatures {
			if x, handled := l.replaceTemplateCall(n, recv, args); handled {
				return x
			}
		}
		l.diagf(args[1], "unsupported-regex", "replace requires a literal replacement without dollar substitutions")
		return nil
	}
	with := l.expr(args[1])
	if with == nil {
		return nil
	}
	if args[0].Kind == ast.KindRegularExpressionLiteral {
		if (args[0].Text() == `/\r/g` || args[0].Text() == `/\n/g`) && args[1].Kind == ast.KindStringLiteral && !strings.Contains(args[1].Text(), "$") {
			needle := "\r"
			if args[0].Text() == `/\n/g` {
				needle = "\n"
			}
			l.diagf(n, "note-regex-mapped", "literal global line-break replacement")
			return l.rtOp("string.replaceAll", recv, hir.T(hir.String), hir.L(hir.T(hir.String), needle), with)
		}
		if (args[0].Text() == `/^/g` || args[0].Text() == `/$/g`) || strings.Contains(args[0].Text(), `\0`) {
			l.diagf(n, "unsupported-regex", "anchor or octal replacement semantics are not lowered")
			return nil
		}
		pattern := l.regexLiteral(args[0])
		if pattern == nil {
			return nil
		}
		return l.rtOp("string.replaceRegex", recv, hir.T(hir.String), pattern, with)
	}
	// A dynamic pattern (new RegExp(...)): map through the runtime replace.
	pat := l.expr(args[0])
	if pat != nil && pat.Type.Kind == hir.RegExp {
		return l.rtOp("string.replaceRegex", recv, hir.T(hir.String), pat, with)
	}
	if args[0].Kind == ast.KindStringLiteral {
		needle, ok := l.simpleRegexText(args[0].Text())
		if ok {
			l.diagf(n, "note-regex-mapped", "string replace with literal %q mapped to replaceAll", needle)
			return l.rtOp("string.replaceAll", recv, hir.T(hir.String), hir.L(hir.T(hir.String), needle), with)
		}
	}
	if pat != nil && pat.Type.Kind == hir.String {
		if n.Expression().Name().Text() == "replace" {
			l.diagf(n, "note-replace-first", "string replace with a dynamic string pattern replaces the first occurrence")
			return l.rtOp("string.replaceFirst", recv, hir.T(hir.String), pat, with)
		}
		l.diagf(n, "note-replace-all", "replaceAll with a dynamic string pattern")
		return l.rtOp("string.replaceAll", recv, hir.T(hir.String), pat, with)
	}
	l.diagf(n, "unsupported-regex", "replace with a non-literal pattern is not lowered")
	return nil
}

// simpleRegexText accepts a plain string pattern (any characters, used as a
// literal needle).
func (l *lowerer) simpleRegexText(text string) (string, bool) {
	return text, true
}

// simpleRegex accepts literal patterns with the global flag and decodes escapes.
func (l *lowerer) simpleRegex(n *ast.Node) (string, bool) {
	text := n.Text() // /pattern/flags
	slash := strings.LastIndex(text[1:], "/")
	if slash < 0 {
		l.diagf(n, "unsupported-regex", "malformed regular expression %s", text)
		return "", false
	}
	pattern := text[1 : 1+slash]
	flags := text[2+slash:]
	if flags != "g" {
		l.diagf(n, "unsupported-regex", "regular expression /%s/%s: only the global flag is mapped", pattern, flags)
		return "", false
	}
	var decoded strings.Builder
	for i := 0; i < len(pattern); i++ {
		if pattern[i] == '\\' {
			i++
			if i >= len(pattern) {
				break
			}
			if ch, ok := regexCharEscapes[pattern[i]]; ok && !(pattern[i] == '0' && i+1 < len(pattern) && pattern[i+1] >= '0' && pattern[i+1] <= '9') {
				decoded.WriteString(ch)
				continue
			}
		} else if !strings.ContainsRune(".^$*+?()[]{}|", rune(pattern[i])) {
			decoded.WriteByte(pattern[i])
			continue
		}
		l.diagf(n, "unsupported-regex", "regular expression /%s/g is not a literal pattern", pattern)
		return "", false
	}
	if decoded.Len() == 0 {
		l.diagf(n, "unsupported-regex", "empty regular expression is not lowered")
		return "", false
	}
	l.diagf(n, "note-regex-mapped", "regex /%s/g mapped to string.replaceAll", pattern)
	return decoded.String(), true
}

var regexCharEscapes = map[byte]string{
	'n': "\n", 'r': "\r", 't': "\t", 'v': "\v", 'f': "\f", '0': "\x00",
	'\\': "\\", '/': "/", '.': ".", '*': "*", '+': "+", '?': "?", '(': "(", ')': ")",
	'[': "[", ']': "]", '{': "{", '}': "}", '^': "^", '$': "$", '|': "|", '-': "-",
}

// callArgs lowers arguments against the lowered parameter list. A trailing
// variadic parameter collects the remaining arguments (or a spread); omitted
// optional parameters pass undefined.
func (l *lowerer) callArgs(at *ast.Node, args []*ast.Node, params []hir.Param) ([]*hir.Expr, bool) {
	m := &hir.Method{Params: params}
	return l.callArgsMethod(at, args, m, 0)
}

// newExpression lowers allocations of lowered classes; `new Set([..])` is
// only allowed in statement contexts (see collectionInit).
func (l *lowerer) newExpression(n *ast.Node) *hir.Expr {
	if sym := l.resolve(n.Expression()); sym != nil && sym.Name == "Promise" && l.librarySymbol(sym) {
		l.diagf(n, "unsupported-async", "Promise constructors are refused: executor settlement and deferred resolve require a scheduler")
		return nil
	}
	if x, ok := l.newRegExp(n); ok {
		return x
	}
	sym := l.resolve(n.Expression())
	if sym != nil && sym.Name == "Error" && l.classOf(sym) == nil {
		f := l.fileOfSymbol(sym)
		if f != nil && strings.Contains(f.FileName(), "lib.") {
			if len(n.Arguments()) > 1 {
				l.diagf(n, "unsupported-new", "Error accepts at most one message in this lowering")
				return nil
			}
			message := hir.L(hir.T(hir.String), "")
			if len(n.Arguments()) == 1 {
				message = l.expr(n.Arguments()[0])
			}
			if message == nil {
				return nil
			}
			return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: hir.Ref(l.builtinError()), Args: []*hir.Expr{l.coerce(message, hir.T(hir.Optional, hir.T(hir.String)))}}
		}
	}
	// Construct through descriptor-valued locals as well as computed accesses.
	if (l.classOf(sym) == nil || l.classOf(sym).Scoped) && (sym == nil || !librarySetName(sym.Name) && !libraryMapName(sym.Name) && sym.Name != "Array") {
		cv := l.expr(n.Expression())
		if cv != nil && cv.Type.Kind == hir.Dynamic {
			cv = l.rtOp("dynamic.asClassValue", cv, hir.T(hir.ClassValue))
		}
		if cv != nil && cv.Type.Kind == hir.Optional && cv.Type.Args[0].Kind == hir.ClassValue {
			cv = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: hir.T(hir.ClassValue), X: cv}
		}
		if cv != nil && cv.Type.Kind == hir.ClassValue && (len(n.Arguments()) == 0 || l.unprunedFeatures) {
			result := l.mapCheckerType(n, l.ck.GetTypeAtLocation(n))
			if result.Kind == hir.Dynamic {
				result = hir.Ref(hir.RootObject)
			}
			if l.hint.Kind == hir.ClassRef || l.hint.Kind == hir.InterfaceRef {
				result = l.hint
			}
			if len(n.Arguments()) == 0 {
				return l.rtOp("classvalue.new", cv, result)
			}
			saved := l.tempInit(n.Expression(), cv.Type, cv)
			arrayType := hir.T(hir.Array, hir.T(hir.Dynamic))
			values := l.tempVar(n, arrayType)
			for _, arg := range n.Arguments() {
				if arg.Kind == ast.KindSpreadElement {
					l.diagf(arg, "unsupported-constructor", "dynamic constructor spread arguments are unsupported")
					return nil
				}
				value := l.expr(arg)
				if value == nil {
					return nil
				}
				l.pendStmt(&hir.Stmt{Kind: hir.ExprStmt, X: l.rtOp("array.push", values, hir.T(hir.I32), l.coerce(value, hir.T(hir.Dynamic)))})
			}
			return l.rtOp("classvalue.newArgs", saved, result, values)
		}
	}
	// Context supplies the element types of an empty collection before
	// trying explicit arguments (which otherwise diagnose missing arguments).
	if sym != nil && l.librarySymbol(sym) && len(n.Arguments()) == 0 && len(n.TypeArguments()) == 0 {
		kind := hir.Void
		switch sym.Name {
		case "Set", "WeakSet":
			kind = hir.OrderedSet
		case "Map", "WeakMap":
			kind = hir.OrderedMap
		case "Array":
			kind = hir.Array
		}
		if kind != hir.Void {
			typ := l.hint
			if typ.Kind == hir.Optional {
				typ = typ.Args[0]
			}
			if typ.Kind != kind {
				if context := l.ck.GetContextualType(n, 0); context != nil {
					typ = l.mapCheckerType(n, context)
				}
			}
			if typ.Kind == kind {
				return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ}
			}
		}
	}
	// Empty library collections: new Set<T>(), new Map<K,V>().
	if t := n.Expression(); t != nil && t.Kind == ast.KindIdentifier && len(n.Arguments()) == 0 {
		switch t.Text() {
		case "Set", "WeakSet":
			if elem, ok := l.typeArgAt(n, 0); ok {
				l.diagf(n, "note-empty-set", "new Set<T>() lowered to an empty ordered set")
				typ := hir.T(hir.OrderedSet, elem)
				return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ}
			}
		case "Map", "WeakMap":
			k, ok1 := l.typeArgAt(n, 0)
			v, ok2 := l.typeArgAt(n, 1)
			if ok1 && ok2 {
				l.diagf(n, "note-empty-map", "new Map<K,V>() lowered to an empty ordered map")
				typ := hir.T(hir.OrderedMap, k, v)
				return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ}
			}
		}
	}
	// new Set(existingSet): a copy.
	if t := n.Expression(); t != nil && t.Kind == ast.KindIdentifier && t.Text() == "Set" {
		args := n.Arguments()
		if len(args) == 1 {
			// The Set result's construction context is not the iterable's
			// storage type. In particular, a conditional's empty array arm
			// must not become a Set while its map arm stays an Array.
			savedHint := l.hint
			l.hint = hir.Type{}
			a := l.expr(args[0])
			l.hint = savedHint
			if a != nil && a.Type.Kind == hir.Array && a.Type.Args[0].Kind != hir.Dynamic && a.Type.Args[0].Kind != hir.Optional {
				typ := hir.T(hir.OrderedSet, a.Type.Args[0])
				fresh := &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ}
				return l.rtOp("set.fromArray", fresh, typ, a)
			}
			if a != nil && a.Type.Kind == hir.OrderedSet {
				l.diagf(n, "note-set-copy", "new Set(set) lowered to a copy")
				return l.rtOp("set.copy", a, a.Type, a)
			}
			if a != nil && a.Type.Kind == hir.Array {
				return l.setFromArray(n, a)
			}
			if a != nil && a.Type.Kind == hir.Optional && a.Type.Args[0].Kind == hir.Array {
				return l.setFromOptionalArray(n, a)
			}
		}
	}
	if t := n.Expression(); l.unprunedFeatures && t != nil && t.Kind == ast.KindIdentifier && t.Text() == "Map" && len(n.Arguments()) == 1 && n.Arguments()[0].Kind != ast.KindSpreadElement {
		if sym := l.resolve(t); sym != nil && l.librarySymbol(sym) && l.classOf(sym) == nil {
			return l.mapFromIterable(n, n.Arguments()[0])
		}
	}
	// new Array<T>(n): n still-undefined slots.
	if t := n.Expression(); t != nil && t.Kind == ast.KindIdentifier && t.Text() == "Array" {
		elem, ok := l.typeArgAt(n, 0)
		if ok && len(n.Arguments()) == 1 {
			sz := l.indexValue(l.expr(n.Arguments()[0]))
			if sz != nil && sz.Type.Kind == hir.I32 {
				l.diagf(n, "note-array-size", "new Array<T>(n) lowered to n undefined slots")
				typ := hir.T(hir.Array, elem)
				return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ, Args: []*hir.Expr{sz}}
			}
		}
	}
	c := l.classOf(l.resolve(n.Expression()))
	if c == nil {
		name := "?"
		if n.Expression().Kind == ast.KindIdentifier {
			name = n.Expression().Text()
		}
		l.diagf(n, "unsupported-new", "new %s is not a lowered class", name)
		return nil
	}
	if c.Abstract {
		l.diagf(n, "unsupported-new", "new abstract class %s", c.Name)
		return nil
	}
	x := &hir.Expr{Kind: hir.New, Node: l.node(n), Type: hir.Ref(c.Name)}
	ctor := l.constructorOf(c)
	if ctor == nil {
		if len(n.Arguments()) > 0 {
			l.diagf(n, "unsupported-new", "new %s with arguments but no lowered constructor", c.Name)
			return nil
		}
		return x
	}
	args, ok := l.callArgs(n, n.Arguments(), ctor.Params)
	if !ok {
		return nil
	}
	x.Args = args
	return x
}

// constructorOf resolves c's own or inherited constructor.
func (l *lowerer) constructorOf(c *hir.Class) *hir.Method {
	for name := c.Name; name != ""; {
		var found *hir.Class
		for _, x := range l.out.Classes {
			if x.Name == name {
				found = x
				break
			}
		}
		if found == nil {
			return nil
		}
		if found.Ctor != nil {
			return found.Ctor
		}
		name = found.Super
	}
	return nil
}

func (l *lowerer) binary(n *ast.Node) *hir.Expr {
	b := n.AsBinaryExpression()
	op := b.OperatorToken.Kind
	switch op {
	case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
		return l.equality(n, b, false)
	case ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken:
		return l.equality(n, b, true)
	case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken:
		if !l.ck.GetTypeAtLocation(n).IsBooleanLike() {
			x := l.expr(b.Left)
			if x == nil {
				return nil
			}
			x = l.tempInit(n, x.Type, x)
			hint := l.hint
			base := x.Type
			if base.Kind == hir.Optional {
				base = base.Args[0]
			}
			emptyArray := base.Kind == hir.Array && b.Right.Kind == ast.KindArrayLiteralExpression && len(b.Right.AsArrayLiteralExpression().Elements.Nodes) == 0
			emptyRecord := base.Kind == hir.OrderedMap && b.Right.Kind == ast.KindObjectLiteralExpression && len(b.Right.AsObjectLiteralExpression().Properties.Nodes) == 0
			if emptyArray || emptyRecord {
				l.hint = base
			}
			y := l.expr(b.Right)
			l.hint = hint
			if y == nil {
				return nil
			}
			var typ hir.Type
			if (base.Kind == hir.Array || emptyRecord) && base.Equal(y.Type) {
				typ = base
			} else {
				typ = l.mapCheckerType(n, l.ck.GetTypeAtLocation(n))
			}
			if typ.Kind == hir.Dynamic && base.Kind == hir.Dynamic && l.primitiveHint(hint) {
				// `box?.DDTEXT || ""` into a string result: the taken tagged
				// operand is unboxed as the result's primitive (raises for
				// another payload).
				typ = hint
			}
			if typ.Kind == hir.Dynamic {
				l.diagf(n, "unsupported-shortcircuit", "mixed tagged operands require value-preserving truthiness")
				return nil
			}
			condition := &hir.Expr{Kind: hir.ToBoolean, Type: hir.T(hir.Bool), X: x}
			left, right := l.taggedOperand(x, typ), l.coerce(y, typ)
			// Reference types use an initial reference for undefined. A TS
			// assertion can erase absence from the checker type without making
			// the runtime object present (`value as Class || undefined`). Keep
			// the undefined arm typed as that same nullable reference, rather
			// than coercing an optional tagged value or dropping the truth test.
			if op == ast.KindBarBarToken && (typ.Kind == hir.ClassRef || typ.Kind == hir.InterfaceRef) && isUndefinedKeyword(b.Right) && y.Kind == hir.Lit && y.Value == nil {
				right = &hir.Expr{Kind: hir.Narrow, Node: y.Node, Type: typ, X: &hir.Expr{Kind: hir.Lit, Node: y.Node, Type: hir.T(hir.Optional, typ)}}
			}
			if x.Type.Kind == hir.Optional && x.Type.Args[0].Equal(typ) && op == ast.KindBarBarToken {
				left = &hir.Expr{Kind: hir.Narrow, Type: typ, X: x}
			}
			if !l.acceptsType(typ, left.Type) || !l.acceptsType(typ, right.Type) {
				l.diagf(n, "unsupported-shortcircuit", "operands cannot preserve the result type %s (left %s, right %s)", typ.String(), left.Type.String(), right.Type.String())
				return nil
			}
			if op == ast.KindAmpersandAmpersandToken {
				left, right = right, left
			}
			return &hir.Expr{Kind: hir.Conditional, Node: l.node(n), Type: typ, X: condition, Y: left, Z: right}
		}
		hop := "&&"
		if op == ast.KindBarBarToken {
			hop = "||"
		}
		x, y := l.condition(b.Left), l.condition(b.Right)
		if x == nil || y == nil {
			return nil
		}
		return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: hop, Type: hir.T(hir.Bool), X: x, Y: y}
	case ast.KindLessThanToken, ast.KindLessThanEqualsToken, ast.KindGreaterThanToken, ast.KindGreaterThanEqualsToken:
		x, y := l.expr(b.Left), l.expr(b.Right)
		if x == nil || y == nil {
			return nil
		}
		cop := map[ast.Kind]string{
			ast.KindLessThanToken: "<", ast.KindLessThanEqualsToken: "<=",
			ast.KindGreaterThanToken: ">", ast.KindGreaterThanEqualsToken: ">="}[op]
		if x.Type.Kind == hir.Optional || y.Type.Kind == hir.Optional {
			return l.optionalRelation(n, cop, x, y)
		}
		return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: cop, Type: hir.T(hir.Bool), X: x, Y: y}
	case ast.KindPlusToken:
		if l.ck.GetTypeAtLocation(n).IsStringLike() {
			x, y := l.expr(b.Left), l.expr(b.Right)
			if x == nil || y == nil {
				return nil
			}
			x, y = l.primitiveString(n, x), l.primitiveString(n, y)
			if x == nil || y == nil {
				return nil
			}
			return l.rtOp("string.concat", x, hir.T(hir.String), y)
		}
		return l.arithmetic(n, b, "+")
	case ast.KindMinusToken:
		return l.arithmetic(n, b, "-")
	case ast.KindAsteriskToken:
		return l.arithmetic(n, b, "*")
	case ast.KindAsteriskAsteriskToken:
		// Only literal integer powers fold; the binary64 result is exact
		// when it stays within 2^53, so the folded literal is the JS value.
		if b.Left.Kind == ast.KindNumericLiteral && b.Right.Kind == ast.KindNumericLiteral {
			base, err1 := strconv.ParseInt(b.Left.Text(), 10, 64)
			exp, err2 := strconv.ParseInt(b.Right.Text(), 10, 64)
			if err1 == nil && err2 == nil && base >= 0 && exp >= 0 && exp <= 63 {
				if v := math.Pow(float64(base), float64(exp)); v <= 1<<53 {
					return hir.L(hir.T(hir.Number), v)
				}
			}
		}
		l.diagf(n, "unsupported-number", "exponentiation is lowered only for literal integer operands with an exact result")
		return nil
	case ast.KindPercentToken:
		if b.Right.Kind == ast.KindNumericLiteral && b.Right.Text() == "2" {
			x := l.expr(b.Left)
			if x != nil {
				return l.rtOp("number.remainder2", x, hir.T(hir.Number))
			}
			return nil
		}
		if b.Right.Kind == ast.KindNumericLiteral {
			divisor := l.numericLiteral(b.Right, hir.T(hir.Number), 1)
			r := numericLiteral(divisor)
			if r.state == 1 && r.lo > 0 {
				return l.arithmetic(n, b, "%")
			}
		}
		l.diagf(n, "unsupported-number", "Number remainder requires the literal divisor 2 or a proven integral dividend")
		return nil
	case ast.KindSlashToken:
		if b.Right.Kind == ast.KindNumericLiteral || b.Right.Kind == ast.KindPrefixUnaryExpression {
			rhs := l.expr(b.Right)
			if rhs != nil && rhs.Kind == hir.Lit {
				v, err := strconv.ParseFloat(fmt.Sprint(rhs.Value), 64)
				if err == nil && v != 0 {
					return l.arithmetic(n, b, "/")
				}
			}
		}
		l.diagf(n, "unsupported-number", "Number division requires a non-zero literal divisor")
		return nil
	case ast.KindInKeyword:
		return l.inOperator(n, b)
	case ast.KindInstanceOfKeyword:
		return l.instanceOf(n)
	case ast.KindQuestionQuestionToken:
		x := l.expr(b.Left)
		if x == nil {
			return nil
		}
		x = l.narrowedOperand(b.Left, x)
		if x.Type.Kind != hir.Optional && x.Type.Kind != hir.Dynamic {
			// The checker proves absence impossible; do not evaluate the RHS.
			return x
		}
		x = l.tempInit(n, x.Type, x)
		base := x.Type
		if base.Kind == hir.Optional {
			base = base.Args[0]
		}
		hint := l.hint
		l.hint = base
		y := l.expr(b.Right)
		l.hint = hint
		if y == nil {
			return nil
		}
		left := x
		if x.Type.Kind == hir.Optional {
			left = &hir.Expr{Kind: hir.Narrow, Type: base, X: x}
		}
		result := y.Type
		if !base.Equal(y.Type) {
			result = l.mapCheckerType(n, l.ck.GetTypeAtLocation(n))
		}
		if result.Kind == hir.Void {
			return nil
		}
		test := &hir.Expr{Kind: hir.IsUndefined, Node: l.node(n), Type: hir.T(hir.Bool), X: x}
		if base.Kind == hir.Dynamic {
			test = l.rtOp("dynamic.isNullish", left, hir.T(hir.Bool))
		}
		return &hir.Expr{Kind: hir.Conditional, Node: l.node(n), Type: result, X: test, Y: l.coerce(y, result), Z: l.coerce(left, result)}

	case ast.KindEqualsToken:
		// Evaluate a property reference before the RHS, once, and return the
		// assigned value (not the receiver). Keep other expression targets
		// fail-closed until their reference evaluation ABI is available.
		if b.Left.Kind == ast.KindPropertyAccessExpression {
			target := l.assignTarget(b.Left)
			if target != nil && target.Kind == hir.FieldGet {
				target.X = l.tempInit(n, target.X.Type, target.X)
				keep := l.hint
				l.hint = target.Type
				value := l.expr(b.Right)
				l.hint = keep
				if value == nil {
					return nil
				}
				value = l.tempInit(n, target.Type, l.coerce(value, target.Type))
				l.pendStmt(&hir.Stmt{Kind: hir.Assign, Node: l.node(n), X: target, Y: value})
				return value
			}
		}
		if b.Left.Kind == ast.KindIdentifier {
			if _, local := l.lookup(b.Left.Text()); local {
				// A local target has no reference to evaluate first: store
				// the RHS, then read the local back, which is the assigned
				// value (nothing runs between the store and the read).
				assign := l.assignment(n, b.Left, b.Right)
				if assign == nil {
					return nil
				}
				l.pendStmt(assign)
				return l.expr(b.Left)
			}
		}
		l.diagf(n, "unsupported-expr", "assignment expression needs a field or local reference")
		return nil
	case ast.KindQuestionQuestionEqualsToken:
		return l.nullishAssignExpr(n)
	case ast.KindPlusEqualsToken, ast.KindMinusEqualsToken, ast.KindAsteriskEqualsToken:
		l.diagf(n, "unsupported-expr", "assignment inside an expression is not lowered")
		return nil
	}
	l.diagf(n, "unsupported-expr", "binary operator %s is not lowered", op.String())
	return nil
}

// Undefined converts to NaN in a relational comparison, so every relational
// operator returns false when either optional primitive is absent. Capture
// both operands before testing the tags: the RHS still executes in that case.
// Mixed primitive coercion remains blocking until its JS semantics are present.
func (l *lowerer) optionalRelation(n *ast.Node, op string, x, y *hir.Expr) *hir.Expr {
	base := func(t hir.Type) hir.Type {
		if t.Kind == hir.Optional {
			return t.Args[0]
		}
		return t
	}
	t := base(x.Type)
	if !t.Equal(base(y.Type)) || (t.Kind != hir.Number && t.Kind != hir.String) {
		l.diagf(n, "unsupported-optional-comparison", "mixed optional comparison requires JavaScript primitive coercion")
		return nil
	}
	x = l.tempInit(n, x.Type, x)
	y = l.tempInit(n, y.Type, y)
	var guards []*hir.Expr
	narrow := func(v *hir.Expr) *hir.Expr {
		if v.Type.Kind != hir.Optional {
			return v
		}
		guards = append(guards, &hir.Expr{Kind: hir.Unary, Op: "!", Type: hir.T(hir.Bool), X: &hir.Expr{Kind: hir.IsUndefined, Type: hir.T(hir.Bool), X: v}})
		return &hir.Expr{Kind: hir.Narrow, Type: t, X: v}
	}
	result := &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: op, Type: hir.T(hir.Bool), X: narrow(x), Y: narrow(y)}
	for i := len(guards) - 1; i >= 0; i-- {
		result = &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: "&&", Type: hir.T(hir.Bool), X: guards[i], Y: result}
	}
	return result
}

func (l *lowerer) arithmetic(n *ast.Node, b *ast.BinaryExpression, op string) *hir.Expr {
	x, y := l.expr(b.Left), l.expr(b.Right)
	if x == nil || y == nil {
		return nil
	}
	if l.unprunedFeatures && !l.integerOptions.AssumeOnlyIntegerCalculations && (optionalNumericType(x.Type) || optionalNumericType(y.Type)) {
		// Numeric coercion happens after both operands are evaluated, even
		// when only the right operand may be absent.
		x, y = l.tempInit(n, x.Type, x), l.tempInit(n, y.Type, y)
		x, y = l.absentNumericOperand(x), l.absentNumericOperand(y)
	}
	x, y = l.presentValue(b.Left, x, hir.T(hir.Number)), l.presentValue(b.Right, y, hir.T(hir.Number))
	return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: op, Type: x.Type, X: x, Y: y}
}

// ToNumber(undefined) is NaN. Keep the operand's evaluation and use the
// existing binary64 NaN-producing operation rather than a checked narrowing
// or an integer zero. Present numeric values retain their original value.
func (l *lowerer) absentNumericOperand(x *hir.Expr) *hir.Expr {
	if !optionalNumericType(x.Type) {
		return x
	}
	base := x.Type.Args[0]
	number := hir.T(hir.Number)
	return &hir.Expr{Kind: hir.Conditional, Node: x.Node, Type: number,
		X: &hir.Expr{Kind: hir.IsUndefined, Type: hir.T(hir.Bool), X: x},
		Y: l.rtOp("string.parseFloatNumber", hir.L(hir.T(hir.String), "NaN"), number),
		Z: l.coerce(&hir.Expr{Kind: hir.Narrow, Type: base, X: x}, number)}
}

func optionalNumericType(t hir.Type) bool {
	return t.Kind == hir.Optional && (t.Args[0].Kind == hir.Number || t.Args[0].Kind == hir.I32 || t.Args[0].Kind == hir.I64)
}

// instanceOf lowers `x instanceof C` to the boolean ancestry test; C may be
// a dynamic class value (a constructor passed around).
func (l *lowerer) instanceOf(n *ast.Node) *hir.Expr {
	b := n.AsBinaryExpression()
	x := l.expr(b.Left)
	if x == nil {
		return nil
	}
	if c := l.classOf(l.resolve(b.Right)); c != nil && !c.Scoped {
		if x.Type.Kind == hir.Dynamic || (x.Type.Kind == hir.Optional && x.Type.Args[0].Kind == hir.Dynamic) {
			// A box holding a string, number or class value is never an
			// instance; an object reference is tested as such.
			l.diagf(n, "note-instanceof-dynamic", "instanceof on a tagged value tests its object reference")
			d := x
			if x.Type.Kind == hir.Optional {
				present := l.tempInit(n, x.Type, x)
				d = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: hir.T(hir.Dynamic), X: present}
				test := &hir.Expr{Kind: hir.InstanceOf, Node: l.node(n), Type: hir.T(hir.Bool), X: l.rtOp("dynamic.asRef", d, hir.Ref(hir.RootObject)), Owner: c.Name}
				defined := &hir.Expr{Kind: hir.Unary, Node: l.node(n), Type: hir.T(hir.Bool), Op: "!", X: &hir.Expr{Kind: hir.IsUndefined, Node: l.node(n), Type: hir.T(hir.Bool), X: present}}
				return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Type: hir.T(hir.Bool), Op: "&&", X: defined, Y: test}
			}
			return &hir.Expr{Kind: hir.InstanceOf, Node: l.node(n), Type: hir.T(hir.Bool), X: l.rtOp("dynamic.asRef", d, hir.Ref(hir.RootObject)), Owner: c.Name}
		}
		if l.unrelatedClasses(x.Type, c.Name) {
			// The HIR static type of x and c share no subclass: the test is
			// the constant false (HIR references are soundly typed).
			l.diagf(n, "note-instanceof-unrelated", "instanceof between unrelated classes is the constant false")
			return &hir.Expr{Kind: hir.Seq, Node: l.node(n), Type: hir.T(hir.Bool), Stmt: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: x}), Y: hir.L(hir.T(hir.Bool), false)}
		}
		return &hir.Expr{Kind: hir.InstanceOf, Node: l.node(n), Type: hir.T(hir.Bool), X: x, Owner: c.Name}
	}
	cv := l.expr(b.Right)
	if cv != nil && cv.Type.Kind == hir.Dynamic && l.unprunedFeatures {
		cv = l.rtOp("dynamic.asClassValue", cv, hir.T(hir.ClassValue))
	}
	if cv != nil && cv.Type.Kind == hir.ClassValue {
		return &hir.Expr{Kind: hir.InstanceOf, Node: l.node(n), Type: hir.T(hir.Bool), X: x, Y: cv}
	}
	l.diagf(n, "unsupported-expr", "instanceof needs a lowered class operand")
	return nil
}

// equality lowers === and !==, mapping comparisons with undefined to the
// explicit IsUndefined node.
func (l *lowerer) equality(n *ast.Node, b *ast.BinaryExpression, negated bool) *hir.Expr {
	// `typeof x === "string"` dispatches on the tagged box.
	for _, pair := range [2][2]*ast.Node{{b.Left, b.Right}, {b.Right, b.Left}} {
		operand, literal := pair[0], pair[1]
		if operand == nil || literal == nil || operand.Kind != ast.KindTypeOfExpression {
			continue
		}
		if literal.Kind == ast.KindStringLiteral && operand.Kind == ast.KindTypeOfExpression {
			return l.typeofCompare(n, operand.AsTypeOfExpression().Expression, literal.Text(), negated)
		}
	}
	if x, ok := l.declaredMethodUndefinedCompare(n, b, negated); ok {
		return x
	}
	leftUndef := l.isUndefinedType(b.Left)
	rightUndef := l.isUndefinedType(b.Right)
	if leftUndef && rightUndef {
		// `x === undefined` where the checker already narrowed x to
		// undefined: still a presence test of x.
		switch {
		case isUndefinedKeyword(b.Right) && !isUndefinedKeyword(b.Left):
			leftUndef = false
		case isUndefinedKeyword(b.Left) && !isUndefinedKeyword(b.Right):
			rightUndef = false
		}
	}
	x, y := l.expr(b.Left), l.expr(b.Right)
	if x == nil || y == nil {
		return nil
	}
	if b.OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken || b.OperatorToken.Kind == ast.KindExclamationEqualsEqualsToken {
		x, y = l.observedArrayIndex(x), l.observedArrayIndex(y)
	}
	// Dynamic uses reference storage but can carry a primitive boolean.
	// Keep its tag for equality instead of applying the object-only proof.
	tagged := func(t hir.Type) bool {
		return t.Kind == hir.Dynamic || t.Kind == hir.Optional && t.Args[0].Kind == hir.Dynamic
	}
	if (x.Type.Kind == hir.Bool && y.Type.IsRef() && !tagged(y.Type)) || (y.Type.Kind == hir.Bool && x.Type.IsRef() && !tagged(x.Type)) {
		// An object is never equal to a boolean (`this.conf === true` under
		// a ts-ignore): the operands are evaluated, the result is constant.
		l.diagf(n, "note-equality-unrelated", "equality between a reference and a boolean is the constant %v", negated)
		var effects []*hir.Stmt
		for _, operand := range []*hir.Expr{x, y} {
			if operand.Kind != hir.Lit && operand.Kind != hir.Local && operand.Kind != hir.This {
				effects = append(effects, &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: operand})
			}
		}
		if len(effects) == 0 {
			return hir.L(hir.T(hir.Bool), negated)
		}
		return &hir.Expr{Kind: hir.Seq, Node: l.node(n), Type: hir.T(hir.Bool), Stmt: hir.B(effects...), Y: hir.L(hir.T(hir.Bool), negated)}
	}
	loose := b.OperatorToken.Kind == ast.KindEqualsEqualsToken || b.OperatorToken.Kind == ast.KindExclamationEqualsToken
	if leftUndef != rightUndef {
		// Preserve both operand effects even for a statically undefined call.
		x, y = l.tempInit(n, x.Type, x), l.tempInit(n, y.Type, y)
		operand := x
		if leftUndef {
			operand = y
		}
		test := hir.L(hir.T(hir.Bool), false)
		if operand.Type.Kind == hir.Optional || operand.Type.IsRef() {
			test = &hir.Expr{Kind: hir.IsUndefined, Node: l.node(n), Type: hir.T(hir.Bool), X: operand}
			base := operand.Type
			if base.Kind == hir.Optional {
				base = base.Args[0]
			}
			if loose && base.Kind == hir.Dynamic {
				test = l.rtOp("dynamic.isNullish", l.coerce(operand, hir.T(hir.Dynamic)), hir.T(hir.Bool))
			}
		}
		if negated {
			return &hir.Expr{Kind: hir.Unary, Node: l.node(n), Op: "!", Type: hir.T(hir.Bool), X: test}
		}
		return test
	}
	// Match arrays encode null as an absent reference, not as Dynamic's
	// distinct undefined tag. Preserve JS null checks without boxing it.
	for _, pair := range []struct {
		node, other *ast.Node
		value       *hir.Expr
	}{{b.Left, b.Right, x}, {b.Right, b.Left, y}} {
		if pair.other.Kind == ast.KindNullKeyword && l.isMatchArrayType(l.ck.GetTypeAtLocation(pair.node)) {
			test := &hir.Expr{Kind: hir.IsUndefined, Node: l.node(n), Type: hir.T(hir.Bool), X: pair.value}
			if value := pair.value; value.Kind == hir.RuntimeOp && value.Op == "string.match" {
				// A null check does not read captures (which may be absent).
				present := l.rtOp("regexp.match_test", value.Args[0], hir.T(hir.Bool), value.X)
				test = &hir.Expr{Kind: hir.Unary, Node: l.node(n), Type: hir.T(hir.Bool), Op: "!", X: present}
			}
			if negated {
				return &hir.Expr{Kind: hir.Unary, Node: l.node(n), Op: "!", Type: hir.T(hir.Bool), X: test}
			}
			return test
		}
	}
	structuralIdentity := l.unprunedFeatures && (l.dataShapeSubtype(x.Type, y.Type) || l.dataShapeSubtype(y.Type, x.Type) || x.Type.Kind == hir.Array && y.Type.Kind == hir.Array && !x.Type.Equal(y.Type))
	if tagged(x.Type) || tagged(y.Type) || structuralIdentity {
		if loose && !structuralIdentity {
			l.diagf(n, "unsupported-dynamic-comparison", "loose tagged equality requires JavaScript coercion")
			return nil
		}
		test := l.rtOp("dynamic.strictEquals", l.coerce(x, hir.T(hir.Dynamic)), hir.T(hir.Bool), l.coerce(y, hir.T(hir.Dynamic)))
		if negated {
			return &hir.Expr{Kind: hir.Unary, Node: l.node(n), Op: "!", Type: hir.T(hir.Bool), X: test}
		}
		return test
	}

	if x.Type.Kind == hir.Optional && x.Type.Args[0].Equal(y.Type) {
		y = l.optionalView(y, x.Type)
	}
	if y.Type.Kind == hir.Optional && y.Type.Args[0].Equal(x.Type) {
		x = l.optionalView(x, y.Type)
	}
	// Nullable interface views still compare object identity. Convert the
	// present operand to the accepted interface before adding absence; never
	// narrow the optional operand (undefined must compare unequal, not throw).
	if x.Type.IsRef() && y.Type.Kind == hir.Optional && y.Type.Args[0].IsRef() && l.acceptsType(y.Type.Args[0], x.Type) {
		x = l.optionalView(l.coerce(x, y.Type.Args[0]), y.Type)
	}
	if y.Type.IsRef() && x.Type.Kind == hir.Optional && x.Type.Args[0].IsRef() && l.acceptsType(x.Type.Args[0], y.Type) {
		y = l.optionalView(l.coerce(y, x.Type.Args[0]), x.Type)
	}
	if !x.Type.Equal(y.Type) && x.Type.IsRef() && y.Type.IsRef() {
		if l.acceptsType(x.Type, y.Type) {
			y = &hir.Expr{Kind: hir.Cast, Type: x.Type, X: y}
		} else if l.acceptsType(y.Type, x.Type) {
			x = &hir.Expr{Kind: hir.Cast, Type: y.Type, X: x}
		}
	}
	op := "=="
	if negated {
		op = "!="
	}
	return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: op, Type: hir.T(hir.Bool), X: x, Y: y}
}

func (l *lowerer) isUndefinedType(n *ast.Node) bool {
	t := l.ck.GetTypeAtLocation(n)
	return t != nil && t.Flags()&checker.TypeFlagsUndefined != 0
}

func (l *lowerer) prefixUnary(n *ast.Node) *hir.Expr {
	u := n.AsPrefixUnaryExpression()
	switch u.Operator {
	case ast.KindPlusPlusToken, ast.KindMinusMinusToken:
		return l.updateExpression(n, u.Operand, u.Operator, true)
	case ast.KindExclamationToken:
		x := l.condition(u.Operand)
		if x == nil {
			return nil
		}
		return &hir.Expr{Kind: hir.Unary, Node: l.node(n), Op: "!", Type: hir.T(hir.Bool), X: x}
	case ast.KindMinusToken:
		if u.Operand != nil && u.Operand.Kind == ast.KindNumericLiteral {
			return l.numericLiteral(u.Operand, hir.T(hir.Number), -1)
		}
		x := l.expr(u.Operand)
		if x == nil {
			return nil
		}
		return &hir.Expr{Kind: hir.Unary, Node: l.node(n), Op: "-", Type: x.Type, X: x}
	}
	l.diagf(n, "unsupported-expr", "unary %s is not lowered", u.Operator.String())
	return nil
}

// asExpression keeps the checker's proof: the operand is lowered with its
// natural type and viewed as the asserted type. A Dynamic operand unboxes;
// a cast to a vendored but not-lowered class becomes a lazily grown view
// interface through an unchecked Cast.
func (l *lowerer) asExpression(n *ast.Node) *hir.Expr {
	if n.Type() != nil && n.Type().Kind == ast.KindTypeReference && typeRefName(n.Type()) == "const" {
		return l.expr(n.Expression())
	}
	x := l.expr(n.Expression())
	if x == nil {
		return nil
	}
	t := l.ck.GetTypeAtLocation(n)
	if t == nil {
		return x
	}
	before := len(l.diags)
	mapped := l.mapCheckerType(n, t)
	if hasBlocking(l.diags[before:]) {
		l.diags = l.diags[:before]
		return x
	}
	if l.unprunedFeatures && x.Type.Kind == hir.ClassRef && mapped.Kind == hir.Optional &&
		mapped.Args[0].Kind == hir.ClassRef && l.acceptsType(x.Type, mapped.Args[0]) {
		value := x
		if !x.Type.Equal(mapped.Args[0]) {
			value = l.rtOp("object.checkedClassView", x, mapped.Args[0])
		}
		return l.optionalView(value, mapped)
	}
	if l.unprunedFeatures && x.Type.Kind == hir.Optional && mapped.Kind == hir.Optional &&
		x.Type.Args[0].Kind == hir.ClassRef && mapped.Args[0].Kind == hir.ClassRef &&
		l.acceptsType(x.Type.Args[0], mapped.Args[0]) && !x.Type.Equal(mapped) {
		// Assertions erase in JS. Keep undefined and check only the present
		// nominal downcast using the existing trap-only class-view boundary.
		saved := l.tempInit(n, x.Type, x)
		present := &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: x.Type.Args[0], X: saved}
		value := l.rtOp("object.checkedClassView", present, mapped.Args[0])
		return &hir.Expr{Kind: hir.Conditional, Node: l.node(n), Type: mapped,
			X: &hir.Expr{Kind: hir.IsUndefined, Type: hir.T(hir.Bool), X: saved},
			Y: &hir.Expr{Kind: hir.Lit, Type: mapped}, Z: value}
	}
	switch {
	case x.Type.Kind == hir.Dynamic && mapped.Kind == hir.String:
		return l.rtOp("dynamic.asString", x, hir.T(hir.String))
	case x.Type.Kind == hir.Dynamic && mapped.Kind == hir.ClassValue:
		return l.rtOp("dynamic.asClassValue", x, hir.T(hir.ClassValue))
	case x.Type.Kind == hir.Dynamic && (mapped.Kind == hir.ClassRef || mapped.Kind == hir.InterfaceRef):
		return l.dynamicReference(x, mapped)
	case (mapped.Kind == hir.ClassRef || mapped.Kind == hir.InterfaceRef) && !mapped.Equal(x.Type):
		if mapped.Kind == hir.ClassRef && x.Type.Kind == hir.ClassRef && l.classesByQualifiedName(mapped.Name) != nil {
			// A source-proven nominal downcast is checked by ABAP's ?=. An
			// unproven one stays refused: JavaScript would carry on with the
			// mistyped object where ?= raises.
			if l.pinnedCheckedCast(n) {
				for c := l.classesByQualifiedName(mapped.Name); c != nil; c = l.classesByQualifiedName(c.Super) {
					if c.Super == x.Type.Name {
						return &hir.Expr{Kind: hir.Cast, Node: l.node(n), Type: mapped, X: x}
					}
				}
			}
			if l.unprunedFeatures {
				// TS assertions erase; valid nominal views retain the original
				// object. Unproven downcasts use a checked, trap-only domain on
				// Go; ABAP explicitly refuses this operation rather than exposing
				// a catchable ?= exception as though JS performed a cast.
				if l.acceptsType(mapped, x.Type) {
					return &hir.Expr{Kind: hir.Cast, Node: l.node(n), Type: mapped, X: x}
				}
				if l.acceptsType(x.Type, mapped) || l.commonAncestor(x.Type.Name, mapped.Name) != "" {
					return l.rtOp("object.checkedClassView", x, mapped)
				}
			}
			l.diagf(n, "unsupported-assertion", "type assertion requires checker-proven narrowing of its operand")
			return nil
		}
		l.diagf(n, "note-cast", "cast to %s recorded as an unchecked view", mapped.String())
		return &hir.Expr{Kind: hir.Cast, Node: l.node(n), Type: mapped, X: x}
	}
	return x
}

// objectLiteral constructs a named or synthesized structural data class.
// Spread properties copy the fields of the spread value first.
func (l *lowerer) objectLiteral(n *ast.Node) (out *hir.Expr) {
	defer func() {
		if out != nil && out.Kind == hir.New && out.Type.Kind == hir.ClassRef {
			out.OwnKeys = l.literalOwnKeys(n)
		}
	}()
	hint := l.hint
	if hint.Kind == hir.Optional && len(hint.Args) == 1 {
		hint = hint.Args[0]
	}
	if hint.Kind == hir.InterfaceRef {
		if part, ok := l.unionShapeFor(n, hint); ok {
			hint = part
		}
	}
	if hint.Kind == hir.Dynamic {
		return l.dynamicRecordLiteral(n)
	}
	// A record hint builds a map: spreads copy entries, keys set.
	if hint.Kind == hir.OrderedMap {
		return l.recordLiteral(n, hint)
	}
	var target *hir.Class
	if hint.Kind == hir.ClassRef {
		for _, c := range l.out.Classes {
			if c.Name == hint.Name {
				target = c
				break
			}
		}
	}
	if target == nil {
		// Without a hint, derive the shape from the checker's type of the
		// literal (a synthesized shape class or a record map).
		if t := l.ck.GetTypeAtLocation(n); t != nil {
			before := len(l.diags)
			mapped := l.mapCheckerType(n, t)
			if !hasBlocking(l.diags[before:]) && mapped.Kind != hir.Void {
				l.hint = mapped
				if mapped.Kind == hir.OrderedMap {
					return l.recordLiteral(n, mapped)
				}
				if mapped.Kind == hir.Dynamic {
					return l.dynamicRecordLiteral(n)
				}
				target = shapeClassOf(l.out.Classes, mapped)
			} else {
				l.diags = l.diags[:before]
			}
		}
	}
	if target == nil {
		// A fresh type may contain never[] (or an untyped nested {}) even
		// though its contextual type supplies the full structural layout.
		// Try it only after ordinary mapping fails, preserving existing ABIs.
		if t := l.ck.GetContextualType(n, checker.ContextFlagsNone); t != nil {
			before := len(l.diags)
			mapped := l.mapCheckerType(n, t)
			if !hasBlocking(l.diags[before:]) {
				target = shapeClassOf(l.out.Classes, mapped)
			}
			if target == nil {
				l.diags = l.diags[:before]
			}
		}
	}
	if target == nil {
		// An empty literal with a shape hint constructs the shape with
		// absent optionals; a synthesized checker shape otherwise.
		props := n.AsObjectLiteralExpression().Properties.Nodes
		if len(props) == 0 {
			if hint.Kind == hir.ClassRef {
				for _, c := range l.out.Classes {
					if c.Name != hint.Name || c.Ctor == nil {
						continue
					}
					args := []*hir.Expr{}
					ok := true
					for _, p := range c.Ctor.Params {
						if p.Type.Kind != hir.Optional {
							ok = false
							break
						}
						args = append(args, &hir.Expr{Kind: hir.Lit, Type: p.Type})
					}
					if ok {
						return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: hir.Ref(c.Name), Args: args}
					}
				}
			}
			if t := l.ck.GetTypeAtLocation(n); t != nil {
				if c := l.synthFromProperties(n, l.ck.GetPropertiesOfType(t)); c != nil {
					args := []*hir.Expr{}
					for _, p := range c.Ctor.Params {
						if p.Type.Kind != hir.Optional {
							return nil
						}
						args = append(args, &hir.Expr{Kind: hir.Lit, Type: p.Type})
					}
					return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: hir.Ref(c.Name), Args: args}
				}
			}
		}
		l.diagf(n, "unsupported-type", "object literal needs a named lowered shape")
		return nil
	}
	if l.unprunedFeatures && (l.shapeLike[target.Name] || strings.HasPrefix(target.Name, "shape.")) {
		for _, p := range n.AsObjectLiteralExpression().Properties.Nodes {
			if p.Kind == ast.KindSpreadAssignment {
				// A spread's own keys/presence/order belong to the source
				// instance, not the destination's checker field layout. Keep
				// the runtime snapshot as backing storage for the typed view.
				record := l.dynamicRecordLiteral(n)
				if record == nil {
					return nil
				}
				return l.dynamicReference(record, hir.Ref(target.Name))
			}
		}
	}
	if l.unprunedFeatures && !l.shapeLike[target.Name] && !strings.HasPrefix(target.Name, "shape.") {
		// A class annotation does not run a constructor on a JS literal.
		// Keep its supplied properties in insertion order and attach only the
		// existing certified data view, including inherited/absent fields.
		record := l.dynamicRecordLiteral(n)
		if record == nil {
			return nil
		}
		return l.dynamicReference(record, hir.Ref(target.Name))
	}
	ctor := target.Ctor
	props := n.AsObjectLiteralExpression().Properties.Nodes
	args := make([]*hir.Expr, len(ctor.Params))
	for i := range args {
		if ctor.Params[i].Type.Kind == hir.Optional {
			args[i] = &hir.Expr{Kind: hir.Lit, Type: ctor.Params[i].Type}
		}
	}
	for _, p := range props {
		var value *ast.Node
		var field string
		switch p.Kind {
		case ast.KindShorthandPropertyAssignment:
			value = p.Name()
			field = p.Name().Text()
		case ast.KindPropertyAssignment:
			value = p.Initializer()
			nameNode := propertyNameNode(p)
			if nameNode == nil {
				l.diagf(p, "unsupported-type", "object literal property without a name")
				return nil
			}
			if nameNode.Kind == ast.KindComputedPropertyName {
				// Constant computed keys (enum members) resolve through the
				// checker.
				key, ok := l.constantKeyName(nameNode)
				if !ok {
					l.diagf(p, "unsupported-type", "computed object literal key is not a constant")
					return nil
				}
				field = key
			} else {
				field = nameNode.Text()
			}
		case ast.KindSpreadAssignment:
			// Copy every field of the spread value into its parameter.
			sv := l.expr(p.Expression())
			if sv != nil && sv.Type.Kind == hir.Optional && sv.Type.Args[0].Kind == hir.ClassRef {
				if !l.optionalSpreadArgs(p, sv, ctor, args) {
					return nil
				}
				continue
			}
			if sv == nil || sv.Type.Kind != hir.ClassRef {
				l.diagf(p, "unsupported-type", "spread needs a shape value")
				return nil
			}
			sv = l.tempInit(p, sv.Type, sv)
			l.diagf(p, "note-object-spread", "object spread copies the fields of %s", sv.Type.Name)
			for i, cp := range ctor.Params {
				for _, c := range l.out.Classes {
					if c.Name != sv.Type.Name {
						continue
					}
					for _, f := range c.Fields {
						if f.Name == cp.Name {
							args[i] = l.coerce(&hir.Expr{Kind: hir.FieldGet, Node: l.node(p), Name: f.Name, Type: f.Type, X: sv}, cp.Type)
						}
					}
				}
				// Fields the spread source lacks stay unset here; a later
				// explicit property (or the shape's optionals) fills them.
			}
			continue
		default:
			l.diagf(p, "unsupported-type", "object literal property %s is not lowered", p.Kind.String())
			return nil
		}
		idx := -1
		for i, cp := range ctor.Params {
			if cp.Name == field {
				idx = i
				break
			}
		}
		if idx < 0 {
			l.diagf(p, "unsupported-type", "object literal property %s is not in shape %s", field, target.Name)
			return nil
		}
		l.hint = ctor.Params[idx].Type
		a := l.expr(value)
		l.hint = hint
		if a == nil {
			return nil
		}
		if l.unprunedFeatures {
			a = l.presentValue(value, a, ctor.Params[idx].Type)
		}
		args[idx] = l.coerce(a, ctor.Params[idx].Type)
	}
	for i, a := range args {
		if a == nil {
			l.diagf(n, "unsupported-type", "object literal misses field %s", ctor.Params[i].Name)
			return nil
		}
	}
	return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: hir.Ref(target.Name), Args: args}
}

// shapeClassOf finds the lowered class of a shape type reference.
func shapeClassOf(classes []*hir.Class, t hir.Type) *hir.Class {
	if t.Kind != hir.ClassRef {
		return nil
	}
	for _, c := range classes {
		if c.Name == t.Name {
			return c
		}
	}
	return nil
}

func (l *lowerer) indexValue(x *hir.Expr) *hir.Expr {
	if x != nil && x.Type.Kind == hir.Number {
		return &hir.Expr{Kind: hir.RuntimeOp, Node: x.Node, Op: "number.index", Type: hir.T(hir.I32), X: x}
	}
	return x
}

// templateExpr uses cooked scanner literals and evaluates substitutions once,
// left to right. Reviewed object/array coercion uses the dynamic runtime ABI.
func (l *lowerer) templateExpr(n *ast.Node) *hir.Expr {
	t := n.AsTemplateExpression()
	result := l.expr(t.Head)
	for _, span := range t.TemplateSpans.Nodes {
		part := l.expr(span.Expression())
		if part == nil {
			return nil
		}
		part = l.primitiveString(span, part)
		if part == nil {
			return nil
		}
		tail := l.expr(span.AsTemplateSpan().Literal)
		if result == nil || tail == nil {
			return nil
		}
		result = l.rtOp("string.concat", l.rtOp("string.concat", result, hir.T(hir.String), part), hir.T(hir.String), tail)
	}
	return result
}

// ToString for supported primitive values. Preserve evaluation at the operand
// position, even when an optional needs both a presence test and a payload read.
func (l *lowerer) primitiveString(at *ast.Node, x *hir.Expr) *hir.Expr {
	s := hir.T(hir.String)
	switch x.Type.Kind {
	case hir.String:
		return x
	case hir.Number:
		return l.rtOp("number.toString", x, s)
	case hir.I32:
		return l.rtOp("i32.toString", x, s)
	case hir.I64:
		return l.rtOp("i64.toString", x, s)
	case hir.Bool:
		return &hir.Expr{Kind: hir.Conditional, Type: s, X: x, Y: hir.L(s, "true"), Z: hir.L(s, "false")}
	case hir.Dynamic:
		if l.unprunedFeatures {
			return l.rtOp("dynamic.recordString", x, s)
		}
		return l.rtOp("dynamic.toString", x, s)
	case hir.ClassRef:
		if x.Type.Name == "builtin.Error" {
			return l.errorToString(at, x)
		}
		if l.unprunedFeatures {
			return l.rtOp("dynamic.toString", l.coerce(x, hir.T(hir.Dynamic)), s)
		}
	case hir.InterfaceRef, hir.Array:
		if l.unprunedFeatures {
			return l.rtOp("dynamic.toString", l.coerce(x, hir.T(hir.Dynamic)), s)
		}
	case hir.Optional:
		if !l.unprunedFeatures && x.Type.Args[0].IsRef() && x.Type.Args[0].Kind != hir.Dynamic {
			break
		}
		saved := l.pend
		l.pend = nil
		v := l.tempInit(at, x.Type, x)
		pre := l.pend
		l.pend = saved
		payload := l.primitiveString(at, &hir.Expr{Kind: hir.Narrow, Type: x.Type.Args[0], X: v})
		if payload == nil {
			return nil
		}
		return &hir.Expr{Kind: hir.Seq, Type: s, Stmt: hir.B(pre...), Y: &hir.Expr{Kind: hir.Conditional, Type: s,
			X: &hir.Expr{Kind: hir.IsUndefined, Type: hir.T(hir.Bool), X: v}, Y: hir.L(s, "undefined"), Z: payload}}
	}
	l.diagf(at, "unsupported-expr", "string coercion of %s requires JavaScript ToPrimitive", x.Type)
	return nil
}

// declaredMethodUndefinedCompare: `obj.m === undefined` where m is a method
// declared without `?` on every declaration of its symbol is constant false
// (true for !==). The receiver is still evaluated for its effects.
func (l *lowerer) declaredMethodUndefinedCompare(n *ast.Node, b *ast.BinaryExpression, negated bool) (*hir.Expr, bool) {
	access := b.Left
	if !isUndefinedKeyword(b.Right) {
		if !isUndefinedKeyword(b.Left) {
			return nil, false
		}
		access = b.Right
	}
	if access.Kind != ast.KindPropertyAccessExpression {
		return nil, false
	}
	sym := l.ck.GetSymbolAtLocation(access.AsPropertyAccessExpression().Name())
	if sym == nil || len(sym.Declarations) == 0 {
		return nil, false
	}
	for _, d := range sym.Declarations {
		if d.Kind != ast.KindMethodDeclaration && d.Kind != ast.KindMethodSignature {
			return nil, false
		}
		if d.PostfixToken() != nil && d.PostfixToken().Kind == ast.KindQuestionToken {
			return nil, false
		}
	}
	recv := l.expr(access.AsPropertyAccessExpression().Expression)
	if recv == nil {
		return nil, true
	}
	l.diagf(n, "note-declared-method", "a declared method is never undefined")
	return &hir.Expr{Kind: hir.Seq, Node: l.node(n), Type: hir.T(hir.Bool), Stmt: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: recv}), Y: hir.L(hir.T(hir.Bool), negated)}, true
}

// isConditionOnly reports whether a call's value is only tested for
// truthiness: an if/while condition, possibly under logical negation.
func isConditionOnly(n *ast.Node) bool {
	child, p := n, n.Parent
	for p != nil && p.Kind == ast.KindParenthesizedExpression {
		child, p = p, p.Parent
	}
	if p == nil {
		return false
	}
	switch p.Kind {
	case ast.KindIfStatement:
		return p.AsIfStatement().Expression == child
	case ast.KindWhileStatement:
		return p.AsWhileStatement().Expression == child
	case ast.KindPrefixUnaryExpression:
		return p.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	}
	return false
}

// unionViewFor: the checker's receiver type is a union of classes (undefined
// aside) whose lowered common supertype lacks the member; the synthesized
// union view carries it when every class declares it compatibly.
func (l *lowerer) unionViewFor(x *ast.Node, name string) (hir.Type, *hir.Method, bool) {
	t := l.ck.GetTypeAtLocation(x)
	if t == nil || t.Flags()&checker.TypeFlagsUnion == 0 {
		return hir.Type{}, nil, false
	}
	parts := []hir.Type{}
	for _, c := range t.Types() {
		if c.Flags()&(checker.TypeFlagsUndefined|checker.TypeFlagsNull) != 0 {
			continue
		}
		pt := l.mapCheckerType(x, c)
		if pt.Kind != hir.ClassRef {
			return hir.Type{}, nil, false
		}
		parts = append(parts, pt)
	}
	view, ok := l.unionInterface(x, parts)
	if !ok {
		return hir.Type{}, nil, false
	}
	for _, iface := range l.out.Interfaces {
		if iface.Name != view.Name {
			continue
		}
		for _, m := range iface.Methods {
			if m.Name == name {
				return view, m, true
			}
		}
	}
	return hir.Type{}, nil, false
}

// Discarded arguments are emitted as a prelude. Evaluate the member receiver
// first, before any argument effects, as JavaScript member calls require.
func (l *lowerer) callReceiver(at *ast.Node, recv *hir.Expr, params []hir.Param) *hir.Expr {
	prelude := len(params) > 0 && params[len(params)-1].Variadic
	count := len(at.Arguments())
	for _, arg := range at.Arguments() {
		if arg.Kind != ast.KindSpreadElement {
			continue
		}
		prelude = true
		typ := l.ck.GetTypeAtLocation(arg.Expression())
		if typ != nil && typ.IsTupleType() {
			count--
			for i := 0; l.ck.GetPropertyOfType(typ, itoa(i)) != nil; i++ {
				count++
			}
		}
	}
	if prelude || count > len(params) {
		return l.tempInit(at, recv.Type, recv)
	}
	return recv
}

// callReceiverExpr lowers the receiver in its own type context. The surrounding
// hint describes the call result, which need not have the receiver's shape.
func (l *lowerer) callReceiverExpr(n *ast.Node) *hir.Expr {
	outputHint := l.hint
	l.hint = hir.Type{}
	recv := l.anyCallReceiver(n, l.expr(n))
	l.hint = outputHint
	return recv
}

// expressionOverride is the builder an override supplies for n: the entry
// keyed by n itself, or the nearest enclosing entry whose Expressions
// pattern matches n's exact source span.
func (l *lowerer) expressionOverride(n *ast.Node) func() *hir.Expr {
	if n == nil {
		return nil
	}
	if e, ok := l.overrides[n]; ok && e.Expression != nil {
		return e.Expression
	}
	for parent := n.Parent; parent != nil; parent = parent.Parent {
		if e, ok := l.overrides[parent]; ok {
			patterns := e.Expressions
			if e.Patterns != nil {
				patterns = e.Patterns.Expressions
			}
			if len(patterns) == 0 {
				continue
			}
			span := l.file.Text()[scanner.GetTokenPosOfNode(n, l.file, false):n.End()]
			if build := patterns[span]; build != nil {
				return build
			}
		}
	}
	return nil
}
