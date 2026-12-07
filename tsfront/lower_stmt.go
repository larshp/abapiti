package tsfront

import (
	"strings"

	"github.com/oisee/abapiti/hir"
	"github.com/oisee/abapiti/internal/tsgo/ast"
	"github.com/oisee/abapiti/internal/tsgo/checker"
	"github.com/oisee/abapiti/internal/tsgo/scanner"
)

// Statement lowering. l.scope holds the declared type of every local in
// scope; reads carry the checker's narrowed type through hir.Narrow.

func (l *lowerer) push() { l.scope = append(l.scope, map[string]hir.Type{}) }
func (l *lowerer) pop()  { l.scope = l.scope[:len(l.scope)-1] }
func (l *lowerer) declare(n string, t hir.Type) {
	if len(l.scope) == 0 {
		l.push()
	}
	l.scope[len(l.scope)-1][n] = t
}

// lookup returns the declared type of a local, searching inner scopes first.
func (l *lowerer) lookup(n string) (hir.Type, bool) {
	for i := len(l.scope) - 1; i >= 0; i-- {
		if t, ok := l.scope[i][n]; ok {
			return t, true
		}
	}
	return hir.Type{}, false
}

func (l *lowerer) block(n *ast.Node) *hir.Stmt {
	if e, ok := l.overrides[n]; ok && e.Body != nil {
		return e.Body()
	}
	l.push()
	s := l.stmt(n)
	l.pop()
	return s
}

// stmts lowers one statement to a list: variable statements contribute their
// declarations to the enclosing scope, everything else is a single entry.
func (l *lowerer) stmts(n *ast.Node) []*hir.Stmt {
	saved := l.pend
	l.pend = nil
	out := l.stmtsOwn(n)
	pre := l.pend
	l.pend = saved
	return append(pre, out...)
}

// stmtsOwn lowers the statement; preludes its lowering leaves at statement
// level (a checked conversion of a returned or assigned value) precede it.
func (l *lowerer) stmtsOwn(n *ast.Node) []*hir.Stmt {
	if n != nil && n.Kind == ast.KindVariableStatement {
		if s, ok := l.statementOverride(n); ok {
			return l.overrideDeclarations(n, s)
		}
		list := n.AsVariableStatement().DeclarationList
		if list == nil || list.Kind != ast.KindVariableDeclarationList {
			return nil
		}
		var out []*hir.Stmt
		for _, d := range list.AsVariableDeclarationList().Declarations.Nodes {
			out = append(out, l.varDecl(d)...)
		}
		return out
	}
	s := l.stmt(n)
	if s == nil {
		return nil
	}
	return []*hir.Stmt{s}
}

// statementOverride builds the reviewed replacement of n, if an enclosing
// override names its exact source text.
func (l *lowerer) statementOverride(n *ast.Node) (*hir.Stmt, bool) {
	for parent := n.Parent; parent != nil; parent = parent.Parent {
		if e, ok := l.overrides[parent]; ok {
			patterns := e.Statements
			if e.Patterns != nil {
				patterns = e.Patterns.Statements
			}
			span := l.file.Text()[scanner.GetTokenPosOfNode(n, l.file, false):n.End()]
			if build := patterns[span]; build != nil {
				l.diagf(n, "note-override", "%s: %s", e.ID, e.Rationale)
				built := build()
				l.bindOverrideLocals(n, built)
				return built, true
			}
		}
	}
	return nil, false
}

func (l *lowerer) stmt(n *ast.Node) *hir.Stmt {
	if s, ok := l.statementOverride(n); ok {
		return s
	}
	if control := l.labeledControl[n]; control != nil {
		return control
	}
	switch n.Kind {
	case ast.KindClassDeclaration:
		if l.unprunedFeatures {
			return l.localClassDeclaration(n)
		}
	case ast.KindLabeledStatement:
		return l.labeledStatement(n)
	case ast.KindBlock:
		l.push()
		list := []*hir.Stmt{}
		for _, s := range n.AsBlock().Statements.Nodes {
			list = append(list, l.stmts(s)...)
		}
		l.pop()
		return hir.B(list...)
	case ast.KindVariableStatement:
		if list := l.stmts(n); len(list) == 1 {
			return list[0]
		} else if len(list) > 1 {
			return hir.B(list...)
		}
		return nil
	case ast.KindExpressionStatement:
		return l.expressionStatement(n.Expression())
	case ast.KindIfStatement:
		ifs := n.AsIfStatement()
		s := &hir.Stmt{Kind: hir.If, Node: l.node(n), X: l.condition(ifs.Expression)}
		if value, ok := constantBool(s.X); ok {
			// A branch the constant condition never selects is dead code in
			// JavaScript too; it is not lowered.
			l.diagf(n, "note-dead-branch", "if with a constant condition keeps only the live branch")
			var live *hir.Stmt
			if value {
				live = l.scopeBlock(ifs.ThenStatement)
			} else if ifs.ElseStatement != nil {
				live = l.scopeBlock(ifs.ElseStatement)
			}
			if s.X.Kind == hir.Seq {
				return hir.B(s.X.Stmt, live)
			}
			return live
		}
		if sym, typ, ok := l.definedGuard(ifs.Expression); ok {
			s.Body = l.withGuardStmt(sym, typ, func() *hir.Stmt { return l.scopeBlock(ifs.ThenStatement) })
		} else {
			s.Body = l.scopeBlock(ifs.ThenStatement)
		}
		if ifs.ElseStatement != nil {
			s.Else = l.scopeBlock(ifs.ElseStatement)
		}
		return s
	case ast.KindWhileStatement:
		w := n.AsWhileStatement()
		return &hir.Stmt{Kind: hir.While, Node: l.node(n), X: l.condition(w.Expression), Body: l.scopeBlock(w.Statement)}
	case ast.KindForStatement:
		return l.forStatement(n)
	case ast.KindForOfStatement:
		return l.forOfStatement(n)
	case ast.KindReturnStatement:
		r := n.AsReturnStatement()
		if l.asyncMethods[l.method] {
			return l.asyncReturn(n, r.Expression)
		}
		if r.Expression == nil || (l.method != nil && l.method.Result.Kind == hir.Void && isUndefinedKeyword(r.Expression)) {
			if l.method != nil && l.method.Result.Kind == hir.Optional {
				return &hir.Stmt{Kind: hir.Return, Node: l.node(n), X: &hir.Expr{Kind: hir.Lit, Type: l.method.Result}}
			}
			return &hir.Stmt{Kind: hir.Return, Node: l.node(n)}
		}
		if l.method != nil && l.method.Result.Kind == hir.Void {
			// A no-result ABI still evaluates the returned expression, including
			// assignments and updates, before exiting this function.
			l.hint = l.method.Result
			effect := l.expressionStatement(r.Expression)
			l.hint = hir.Type{}
			if effect != nil && effect.Kind == hir.ExprStmt && effect.X != nil && effect.X.Type.Kind == hir.Void {
				// Returning a no-result call already has the correct ABI. Keep
				// its established HIR shape and emitted site locations.
				return &hir.Stmt{Kind: hir.Return, Node: l.node(n), X: effect.X}
			}
			return hir.B(effect, &hir.Stmt{Kind: hir.Return, Node: l.node(n)})
		}
		l.hint = l.method.Result
		x := l.expr(r.Expression)
		l.hint = hir.Type{}
		if x == nil {
			return nil
		}
		x = l.presentValue(r.Expression, x, l.method.Result)
		return &hir.Stmt{Kind: hir.Return, Node: l.node(n), X: l.coerce(x, l.method.Result)}
	case ast.KindBreakStatement:
		if n.AsBreakStatement().Label != nil {
			l.diagf(n, "unsupported-statement", "unknown break label")
			return nil
		}
		if flag, ok := l.breakViaFlag[n]; ok {
			return hir.B(&hir.Stmt{Kind: hir.Assign, Node: l.node(n), X: flag, Y: hir.L(hir.T(hir.Bool), true)}, &hir.Stmt{Kind: hir.Break, Node: l.node(n)})
		}
		return &hir.Stmt{Kind: hir.Break, Node: l.node(n)}
	case ast.KindContinueStatement:
		if n.AsContinueStatement().Label != nil {
			l.diagf(n, "unsupported-statement", "labelled continue is not lowered")
			return nil
		}
		return &hir.Stmt{Kind: hir.Continue, Node: l.node(n)}
	case ast.KindFunctionDeclaration:
		if n.Name() != nil && l.pendingFns[n.Name().Text()] != nil {
			l.declare(n.Name().Text(), hir.T(hir.Void))
			if l.unprunedFeatures {
				return l.functionBindingPlaceholder(n.Name())
			}
			return nil
		}
		if n.Name() != nil && l.localFns[n.Name().Text()] != nil {
			return nil
		}
	case ast.KindEmptyStatement:
		return nil
	case ast.KindThrowStatement:
		t := n.AsThrowStatement()
		if t.Expression == nil {
			l.diagf(n, "unsupported-statement", "rethrow without an expression")
			return nil
		}
		l.hint = hir.Type{}
		x := l.expr(t.Expression)
		if x == nil {
			return nil
		}
		return &hir.Stmt{Kind: hir.Throw, Node: l.node(n), X: x}
	case ast.KindTryStatement:
		return l.tryStatement(n)
	case ast.KindSwitchStatement:
		return l.switchStatement(n)
	case ast.KindForInStatement:
		if l.generatorYield != nil {
			return l.generatorForIn(n)
		}
		return l.forInStatement(n)
	}
	l.diagf(n, "unsupported-statement", "%s is not lowered", n.Kind.String())
	return nil
}

func (l *lowerer) scopeBlock(n *ast.Node) *hir.Stmt {
	if n == nil {
		return nil
	}
	if n.Kind == ast.KindBlock {
		return l.stmt(n) // stmt(Block) manages the scope itself
	}
	l.push()
	saved := l.pend
	l.pend = nil
	s := l.stmt(n)
	pre := l.pend
	l.pend = saved
	l.pop()
	if len(pre) > 0 && s != nil {
		return hir.B(append(pre, s)...)
	}
	return s
}

// varDecl lowers one variable declaration to one or more statements (a
// collection initializer contributes its construction statements); the
// declaration itself lands in the enclosing scope, never in a nested block.
// Destructuring is rejected.
func (l *lowerer) varDecl(d *ast.Node) []*hir.Stmt {
	if d.Name() != nil && (d.Name().Kind == ast.KindObjectBindingPattern || d.Name().Kind == ast.KindArrayBindingPattern) {
		return l.destructureDecl(d)
	}
	if d.Name() == nil || d.Name().Kind != ast.KindIdentifier || d.Symbol() == nil {
		l.diagf(d, "unsupported-binding", "variable declaration with a binding pattern")
		return nil
	}
	name := d.Name().Text()
	sym := d.Symbol()
	init := d.Initializer()
	if init != nil && (init.Kind == ast.KindArrowFunction || init.Kind == ast.KindFunctionExpression) {
		if _, lifted := l.pendingFns[name]; lifted {
			// Lifted to a method; calls resolve through localFns.
			l.declare(name, hir.T(hir.Void))
			if l.unprunedFeatures {
				return []*hir.Stmt{l.functionBindingPlaceholder(d.Name())}
			}
			return nil
		}
	}
	var typ hir.Type
	var stmts []*hir.Stmt
	var x *hir.Expr
	referenceSet, referenceKeys := l.referenceKeySet(d)
	switch {
	case referenceKeys:
		typ = referenceSet
		x = &hir.Expr{Kind: hir.New, Node: l.node(init), Type: typ}

	case init != nil && (d.Type() == nil || d.Type().Kind == ast.KindAnyKeyword) && l.isNamespaceValue(init):
		x, _ = l.namespaceRef(init)
		typ = x.Type
		l.diagf(d, "note-any-namespace-alias", "namespace alias retains its registry type")
	case init != nil && l.isNewCollection(init):
		var expr *hir.Expr
		stmts, expr = l.collectionInit(init)
		if expr == nil {
			return nil
		}
		typ = expr.Type
		x = expr
	case init != nil && init.Kind == ast.KindArrayLiteralExpression && d.Type() == nil:
		typ = l.mapCheckerType(d, l.ck.GetTypeAtLocation(d))
		if hint, ok := l.testModuleArrayContext(d); ok {
			typ = hint
		}
		typ = l.inferredDeclarationCollection(d, typ)
		if typ.Kind == hir.Void {

			return nil
		}
		if evolved, ok := l.evolvedArrayType(d, typ); ok {
			typ = evolved
		}
		l.hint = typ
		x = l.expr(init)
		l.hint = hir.Type{}
		if x == nil {
			return nil
		}
		typ = x.Type
	default:
		beforeType := len(l.diags)
		switch {
		case d.Type() != nil:
			typ = l.mapTypeNode(d.Type())
		case init != nil:
			typ = l.mapCheckerType(d, l.ck.GetTypeOfSymbol(sym))
		case sym != nil:
			typ = l.mapCheckerType(d, l.ck.GetTypeOfSymbol(sym))
		default:
			l.diagf(d, "unsupported-binding", "variable %s has no type", name)
			return nil
		}
		if typ.Kind == hir.Void {
			typeFailed := hasBlocking(l.diags[beforeType:])
			if init != nil {
				x = l.expr(init)
				// Keep the value exposed by a pinned intrinsic or a concrete
				// implementation with a value-returning signature.
				if x != nil && x.Type.Kind != hir.Void && !typeFailed {
					return []*hir.Stmt{l.localDeclaration(d, name, x.Type, x)}
				}
			}
			if typeFailed {
				// Void is also the failed-type sentinel. Its original diagnostic
				// already explains this binding; it is not a no-result ABI failure.
				return nil
			}
			if !isIntrinsicVoid(l.ck.GetTypeOfSymbol(sym)) {
				l.diagf(d, "unsupported-binding", "local %s has no lowered value type", name)
				return nil
			}
			if init != nil && x == nil {
				return nil
			}
			// A true no-result call runs once, then the local holds undefined.
			typ = hir.T(hir.Optional, hir.T(hir.Dynamic))
			value := &hir.Expr{Kind: hir.Lit, Node: l.node(d), Type: typ}
			if x != nil {
				value = &hir.Expr{Kind: hir.Seq, Node: l.node(d), Type: typ,
					Stmt: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(init), X: x}), Y: value}
			}
			return []*hir.Stmt{l.localDeclaration(d, name, typ, value)}
		}
		if l.comparisonScalar(d, typ) {
			typ = hir.T(hir.Optional, typ)
			if l.erasedScalars == nil {
				l.erasedScalars = map[*ast.Symbol]bool{}
			}
			l.erasedScalars[sym] = true
		}
		if typ.Kind != hir.Optional && init != nil {
			// An initializer that may be undefined makes the local optional.
			if it := l.ck.GetTypeAtLocation(init); it != nil && it.IsUnion() {
				optional := false
				for _, c := range it.AsUnionOrIntersectionType().Types() {
					if c.Flags()&checker.TypeFlagsUndefined != 0 {
						optional = true
					}
				}
				if optional {
					typ = hir.T(hir.Optional, typ)
				}
			}
		}
		if d.Type() == nil && init != nil && d.Parent != nil && d.Parent.Flags&ast.NodeFlagsConst == 0 {
			typ = l.widenLet(d, sym, typ)
		}
		if init != nil {
			// The contextual type makes `undefined` literals well typed.
			l.hint = typ
			x = l.expr(init)
			l.hint = hir.Type{}
			if x == nil {
				return nil
			}
			if d.Type() == nil && l.ck.GetTypeOfSymbol(sym).Flags()&checker.TypeFlagsAny != 0 {
				typ = x.Type
			}
			if d.Type() == nil && l.shapeAliasOf(typ, x.Type) {
				// The checker infers an anonymous shape for a call whose
				// lowered result is the declared data interface.
				typ = x.Type
			}
			// An initializer that yields an optional (map lookups, optional
			// chains) makes the local optional even when the declared type
			// does not spell it out.
			if x.Type.Kind == hir.Optional && typ.Kind != hir.Optional {
				typ = x.Type
			}
		}
	}
	if x != nil {
		x = l.coerce(x, typ)
	}
	return append(stmts, l.localDeclaration(d, name, typ, x))
}

// overrideDeclarations places a reviewed replacement of a variable statement
// in the enclosing scope: a block's statements are spliced in, and each local
// it declares is visible to the statements that follow, as varDecl's are.
func (l *lowerer) overrideDeclarations(n *ast.Node, s *hir.Stmt) []*hir.Stmt {
	out := []*hir.Stmt{s}
	if s.Kind == hir.Block {
		out = s.List
	}
	names := map[string]*ast.Node{}
	if list := n.AsVariableStatement().DeclarationList; list != nil && list.Kind == ast.KindVariableDeclarationList {
		for _, d := range list.AsVariableDeclarationList().Declarations.Nodes {
			if d.Name() != nil && d.Name().Kind == ast.KindIdentifier {
				names[d.Name().Text()] = d
			}
		}
	}
	for _, decl := range out {
		if decl.Kind != hir.VarDecl {
			continue
		}
		if d := names[decl.Name]; d != nil {
			if l.declSymbols == nil {
				l.declSymbols = map[*hir.Stmt]*ast.Symbol{}
			}
			sym := l.ck.GetSymbolAtLocation(d.Name())
			l.declSymbols[decl] = sym
			if l.overrideLocals == nil {
				l.overrideLocals = map[*ast.Symbol]bool{}
			}
			l.overrideLocals[sym] = true
		}
		l.declare(decl.Name, decl.Type)
	}
	return out
}

func (l *lowerer) localDeclaration(d *ast.Node, name string, typ hir.Type, x *hir.Expr) *hir.Stmt {
	decl := &hir.Stmt{Kind: hir.VarDecl, Node: l.node(d), Name: name, Type: typ, X: x}
	if l.declSymbols == nil {
		l.declSymbols = map[*hir.Stmt]*ast.Symbol{}
	}
	l.declSymbols[decl] = l.ck.GetSymbolAtLocation(d.Name())
	l.declare(name, typ)
	return decl
}

// expressionStatement handles assignments (including compound) and calls.
func (l *lowerer) expressionStatement(n *ast.Node) *hir.Stmt {
	if n.Kind == ast.KindYieldExpression {
		return l.generatorYieldStatement(n)
	}
	if n == nil {
		return nil
	}
	if l.isHostProcessCall(n) {
		// Node host I/O (process.stderr.write in performance output): no ABAP
		// equivalent; reaching it raises with the TypeScript location.
		l.diagf(n, "note-host-process", "process host call traps when reached")
		return &hir.Stmt{Kind: hir.Trap, Node: l.node(n), Name: l.trapLocation(n)}
	}
	if n.Kind == ast.KindPostfixUnaryExpression {
		u := n.AsPostfixUnaryExpression()
		if u.Operator == ast.KindPlusPlusToken || u.Operator == ast.KindMinusMinusToken {
			target := l.assignTarget(u.Operand)
			if target == nil {
				return nil
			}
			op := "+"
			if u.Operator == ast.KindMinusMinusToken {
				op = "-"
			}
			if target.Kind == hir.RuntimeOp && target.Op == "regexp.setLastIndex" {
				// re.lastIndex++: read the index once, store it plus one.
				recv := l.tempInit(n, target.X.Type, target.X)
				number := hir.T(hir.Number)
				next := &hir.Expr{Kind: hir.Binary, Node: l.node(n), Type: number, Op: op, X: l.coerce(l.rtOp("regexp.lastIndex", recv, hir.T(hir.I32)), number), Y: hir.L(number, 1)}
				return &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("regexp.setLastIndex", recv, hir.T(hir.Void), next)}
			}
			return &hir.Stmt{Kind: hir.Assign, Node: l.node(n), X: target, Y: &hir.Expr{Kind: hir.Binary, Node: l.node(n), Type: target.Type, Op: op, X: target, Y: hir.L(target.Type, 1)}}
		}
	}
	if n.Kind == ast.KindBinaryExpression {
		b := n.AsBinaryExpression()
		switch b.OperatorToken.Kind {
		case ast.KindEqualsToken:
			return l.assignment(n, b.Left, b.Right)
		case ast.KindQuestionQuestionEqualsToken:
			test, _ := l.nullishAssign(n)
			return test
		case ast.KindBarBarEqualsToken, ast.KindAmpersandAmpersandEqualsToken:
			// `a ||= b` assigns only when a is falsy (`&&=` when truthy);
			// the target reference is a plain local here, so it is read once.
			if b.Left.Kind != ast.KindIdentifier {
				l.diagf(n, "unsupported-expr", "logical assignment is lowered for local targets only")
				return nil
			}
			if _, local := l.lookup(b.Left.Text()); !local {
				l.diagf(n, "unsupported-expr", "logical assignment is lowered for local targets only")
				return nil
			}
			current := l.expr(b.Left)
			if current == nil {
				return nil
			}
			test := l.toBool(b.Left, current)
			if b.OperatorToken.Kind == ast.KindBarBarEqualsToken {
				test = &hir.Expr{Kind: hir.Unary, Node: l.node(n), Op: "!", Type: hir.T(hir.Bool), X: test}
			}
			// RHS prerequisites run only on the assigning branch.
			saved := l.pend
			l.pend = nil
			l.push()
			assign := l.assignment(n, b.Left, b.Right)
			l.pop()
			body := append(l.pend, assign)
			l.pend = saved
			if assign == nil {
				return nil
			}
			return &hir.Stmt{Kind: hir.If, Node: l.node(n), X: test, Body: hir.B(body...)}
		case ast.KindPlusEqualsToken, ast.KindMinusEqualsToken, ast.KindAsteriskEqualsToken:
			op := map[ast.Kind]string{
				ast.KindPlusEqualsToken: "+", ast.KindMinusEqualsToken: "-", ast.KindAsteriskEqualsToken: "*"}[b.OperatorToken.Kind]
			target := l.assignTarget(b.Left)
			if target == nil {
				return nil
			}
			// `x += s` on strings concatenates.
			if l.ck.GetTypeAtLocation(b.Left).IsStringLike() {
				return &hir.Stmt{Kind: hir.Assign, Node: l.node(n), X: target,
					Y: l.rtOp("string.concat", l.expr(b.Left), hir.T(hir.String), l.expr(b.Right))}
			}
			return &hir.Stmt{Kind: hir.Assign, Node: l.node(n), X: target,
				Y: &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: op, Type: target.Type,
					X: target, Y: l.expr(b.Right)}}
		}
	}
	x := l.expr(n)
	if x == nil {
		return nil
	}
	return &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: x}
}

func (l *lowerer) assignment(at *ast.Node, lhs, rhs *ast.Node) *hir.Stmt {
	target := l.assignTarget(lhs)
	if target == nil {
		return nil
	}
	if target.Kind == hir.RuntimeOp && target.Op == "regexp.setLastIndex" {
		v := l.expr(rhs)
		if v == nil {
			return nil
		}
		return &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(at), X: l.rtOp("regexp.setLastIndex", target.X, hir.T(hir.Void), l.coerce(v, hir.T(hir.Number)))}
	}
	if target.Kind == hir.RuntimeOp && target.Op == "dynamic.put" {
		// box[k] = v on a tagged record.
		l.hint = hir.T(hir.Dynamic)
		v := l.expr(rhs)
		l.hint = hir.Type{}
		if v == nil {
			return nil
		}
		put := l.rtOp("dynamic.put", target.X, hir.T(hir.Void), target.Args[0], l.coerce(v, hir.T(hir.Dynamic)))
		return &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(at), X: put}
	}
	if target.Kind == hir.RuntimeOp && target.Op == "map.set" {
		// m[k] = v lowers to map.set(m, k, v).
		l.hint = target.X.Type.Args[1]
		v := l.expr(rhs)
		l.hint = hir.Type{}
		if v == nil {
			return nil
		}
		set := l.rtOp("map.set", target.X, target.X.Type, target.Args[0], l.coerce(v, target.X.Type.Args[1]))
		return &hir.Stmt{Kind: hir.ExprStmt, Node: l.node(at), X: set}
	}
	l.hint = target.Type
	x := l.expr(rhs)
	l.hint = hir.Type{}
	if x == nil {
		return nil
	}
	x = l.coerce(x, target.Type)
	return &hir.Stmt{Kind: hir.Assign, Node: l.node(at), X: target, Y: x}
}

// assignTarget lowers the left side of an assignment: locals, `this.x`
// fields, static fields, map slots and array indexes (including a field of
// an indexed element).
func (l *lowerer) assignTarget(lhs *ast.Node) *hir.Expr {
	if lhs == nil {
		return nil
	}
	switch lhs.Kind {
	case ast.KindElementAccessExpression:
		e := lhs.AsElementAccessExpression()
		recv := l.expr(e.Expression)
		if recv == nil {
			return nil
		}
		if recv.Type.Kind == hir.Optional {
			recv = &hir.Expr{Kind: hir.Narrow, Node: l.node(lhs), Type: recv.Type.Args[0], X: recv}
		}
		arg := l.expr(e.ArgumentExpression)
		if arg == nil {
			return nil
		}
		switch recv.Type.Kind {
		case hir.OrderedMap:
			if recv.Type.Args[0].Kind == hir.String && arg.Type.Kind != hir.String {
				arg = l.primitiveString(lhs, arg)
				if arg == nil {
					return nil
				}
			}
			return &hir.Expr{Kind: hir.RuntimeOp, Node: l.node(lhs), Op: "map.set", Type: recv.Type,
				X: recv, Args: []*hir.Expr{arg, nil}} // filled by the assignment lowering
		case hir.Array:
			return &hir.Expr{Kind: hir.IndexGet, Node: l.node(lhs), Type: recv.Type.Args[0], X: recv, Y: l.indexValue(arg)}
		case hir.ClassRef:
			if arg.Kind == hir.Lit && arg.Value == "__proto__" {
				l.diagf(lhs, "unsupported-assignment", "prototype mutation is not lowered")
				return nil
			}
			if arg.Type.Kind == hir.String {
				return &hir.Expr{Kind: hir.RuntimeOp, Node: l.node(lhs), Op: "dynamic.put", Type: hir.T(hir.Void), X: l.coerce(recv, hir.T(hir.Dynamic)), Args: []*hir.Expr{arg, nil}}
			}
		case hir.Dynamic:
			if arg.Type.Kind == hir.Number {
				arg = l.primitiveString(lhs, arg)
			}
			if arg.Type.Kind == hir.String {
				return &hir.Expr{Kind: hir.RuntimeOp, Node: l.node(lhs), Op: "dynamic.put", Type: hir.T(hir.Void),
					X: recv, Args: []*hir.Expr{arg, nil}} // filled by the assignment lowering
			}
		}
		l.diagf(lhs, "unsupported-assignment", "element assignment on %s is not lowered", recv.Type.Kind)
		return nil
	case ast.KindIdentifier:
		name := lhs.Text()
		if _, ok := l.lookup(name); ok {
			// A guard narrows reads only; the assignment writes the variable.
			target := l.identifier(lhs)
			for target != nil && target.Kind == hir.Narrow && target.X != nil && target.X.Kind == hir.Local {
				target = target.X
			}
			return target
		}
		if sym := l.resolve(lhs); sym != nil {
			if owner, fieldName, ok := l.modvarOf(sym); ok {
				for _, mod := range l.out.Classes {
					if mod.Name != owner {
						continue
					}
					for _, f := range mod.Fields {
						if f.Name == fieldName {
							return &hir.Expr{Kind: hir.StaticGet, Node: l.node(lhs), Owner: mod.Name, Name: fieldName, Type: f.Type}
						}
					}
				}
			}
		}
		l.diagf(lhs, "unsupported-assignment", "assignment to %s is not lowered", name)
	case ast.KindPropertyAccessExpression:
		p := lhs.AsPropertyAccessExpression()
		if p.Name().Text() == "lastIndex" && l.mapCheckerType(p.Expression, l.ck.GetTypeAtLocation(p.Expression)).Kind == hir.RegExp {
			if recv := l.expr(p.Expression); recv != nil {
				return &hir.Expr{Kind: hir.RuntimeOp, Node: l.node(lhs), Type: hir.T(hir.Void), Op: "regexp.setLastIndex", X: recv}
			}
			return nil
		}
		if x, handled := l.unionFieldAccess(lhs); handled {
			return x
		}
		sym := l.resolve(lhs)
		f, hasField := l.fieldOf(sym)
		if sym != nil && hasField {
			if f.Static {
				owner := l.classOf(sym.Parent)
				if p.Expression.Kind == ast.KindThisKeyword {
					owner = l.class
				}
				if owner != nil {
					return &hir.Expr{Kind: hir.StaticGet, Node: l.node(lhs), Owner: owner.Name, Name: f.Name, Type: f.Type}
				}
			}
			if p.Expression.Kind == ast.KindThisKeyword {
				return &hir.Expr{Kind: hir.FieldGet, Node: l.node(lhs), Name: f.Name, Type: f.Type, X: l.this(l.class)}
			}
			recv := l.expr(p.Expression)
			if recv == nil {
				return nil
			}
			if l.unprunedFeatures {
				if target := l.shapeWriteTarget(lhs, recv, f.Name); target != nil {
					return target
				}
			}
			return &hir.Expr{Kind: hir.FieldGet, Node: l.node(lhs), Name: f.Name, Type: f.Type, X: recv}
		}
		if l.unprunedFeatures {
			recv := l.expr(p.Expression)
			if recv != nil {
				if target := l.shapeWriteTarget(lhs, recv, p.Name().Text()); target != nil {
					return target
				}
			}
		}
		l.diagf(lhs, "unsupported-assignment", "assignment to property %s is not lowered", p.Name().Text())
	default:
		l.diagf(lhs, "unsupported-assignment", "assignment target %s is not lowered", lhs.Kind.String())
	}
	return nil
}

// forStatement lowers a classic for loop into initializer statements plus a
// while loop whose body ends with the update. A continue targeting this loop
// executes the update before jumping back to the condition.
func (l *lowerer) forStatement(n *ast.Node) *hir.Stmt {
	f := n.AsForStatement()
	out := []*hir.Stmt{}
	if f.Initializer != nil {
		if f.Initializer.Kind == ast.KindVariableDeclarationList {
			for _, d := range f.Initializer.AsVariableDeclarationList().Declarations.Nodes {
				out = append(out, l.varDecl(d)...)
			}
		} else {
			out = append(out, l.expressionStatement(f.Initializer))
		}
	}
	cond := &hir.Expr{Kind: hir.Lit, Node: l.node(n), Type: hir.T(hir.Bool), Value: true}
	if f.Condition != nil {
		cond = l.condition(f.Condition)
	}
	l.push()
	body := []*hir.Stmt{}
	if f.Statement != nil {
		body = append(body, l.scopeBlock(f.Statement))
	}
	if f.Incrementor != nil {
		update := l.expressionStatement(f.Incrementor)
		for i, statement := range body {
			body[i] = continueWithUpdate(statement, update)
		}
		body = append(body, update)
	}
	l.pop()
	out = append(out, &hir.Stmt{Kind: hir.While, Node: l.node(n), X: cond, Body: hir.B(body...)})
	return hir.B(out...)
}

func (l *lowerer) forOfStatement(n *ast.Node) *hir.Stmt {
	f := n.AsForInOrOfStatement()
	if f.Initializer == nil || f.Initializer.Kind != ast.KindVariableDeclarationList {
		l.diagf(n, "unsupported-statement", "for-of needs a variable declaration")
		return nil
	}
	decls := f.Initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 || decls[0].Name() == nil {
		l.diagf(n, "unsupported-statement", "for-of needs a single binding")
		return nil
	}
	var elemT *checker.Type
	if sym := decls[0].Symbol(); sym != nil {
		elemT = l.ck.GetTypeOfSymbol(sym)
	}
	if elemT == nil {
		elemT = l.ck.GetTypeAtLocation(decls[0])
	}
	if elemT == nil {
		l.diagf(n, "unsupported-statement", "for-of binding without a type")
		return nil
	}
	elem := l.mapCheckerType(decls[0], elemT)
	if loop, ok := l.optionalGeneratorForOf(n, decls[0]); ok {
		return loop
	}
	x := l.expr(f.Expression)
	if x == nil {
		return nil
	}
	if l.unprunedFeatures && x.Type.Kind == hir.Dynamic {
		// Consume only the existing checked any[] reference adapter. Parsed
		// arrays share that storage; other iterable/object payloads refuse.
		// Save the receiver once; ForEach observes its live length/values.
		array := hir.T(hir.Array, hir.T(hir.Dynamic))
		x = l.tempInit(f.Expression, array, l.coerce(x, array))
	}
	if abi := l.generatorABIFor(x.Type); abi != nil {
		if decls[0].Name().Kind != ast.KindIdentifier {
			l.diagf(n, "unsupported-generator", "generator for-of needs an identifier binding")
			return nil
		}
		name := decls[0].Name().Text()
		l.push()
		l.declare(name, abi.element)
		body := l.scopeBlock(f.Statement)
		l.pop()
		return l.generatorLoop(x, name, body)
	}
	if x.Type.Kind == hir.OrderedSet {
		x = l.rtOp("set.values", x, hir.T(hir.Array, x.Type.Args[0]))
	}
	if x.Type.Kind == hir.OrderedMap && decls[0].Name().Kind == ast.KindArrayBindingPattern {
		return l.mapEntriesForOf(n, decls[0].Name(), x)
	}
	if x.Type.Kind == hir.Dynamic {
		// A tagged iterable (including a JSON array with an empty fallback)
		// needs a checked array view before HIR can iterate its elements.
		x = l.coerce(x, hir.T(hir.Array, elem))
	}
	// Indexed record reads use map.get's absence-preserving result even
	// when TypeScript's index signature says the value is an array. A
	// for-of consumes that array directly; retain the checked reference
	// view rather than handing an optional array to HIR ForEach.
	if x.Type.Kind == hir.Optional && len(x.Type.Args) == 1 && x.Type.Args[0].Kind == hir.Array {
		x = &hir.Expr{Kind: hir.Narrow, Node: l.node(f.Expression), Type: x.Type.Args[0], X: x}
	}
	if x.Type.Kind == hir.Array {
		elem = x.Type.Args[0]
	}
	if elem.Kind == hir.Void {
		return nil
	}
	l.push()
	if decls[0].Name().Kind != ast.KindIdentifier {
		// A destructuring binding: loop over a fresh name, then declare the
		// pattern's fields from it.
		l.serial++
		name := "f" + itoa(l.serial)
		l.destructurePattern(decls[0].Name(), hir.V(name, elem))
		body := l.scopeBlock(f.Statement)
		l.pop()
		// The pattern's field declarations were appended to the prelude;
		// splice them into the loop body head.
		pre := l.pend
		l.pend = nil
		return &hir.Stmt{Kind: hir.ForEach, Node: l.node(n), Name: name, Type: elem, X: x,
			Body: hir.B(append(pre, body)...)}
	}
	name := decls[0].Name().Text()
	l.declare(name, elem)
	body := l.scopeBlock(f.Statement)
	l.pop()
	return &hir.Stmt{Kind: hir.ForEach, Node: l.node(n), Name: name, Type: elem, X: x, Body: body}
}

// Nested loops own their continues; do not descend into their bodies.
func continueWithUpdate(statement, update *hir.Stmt) *hir.Stmt {
	if statement == nil || update == nil {
		return statement
	}
	switch statement.Kind {
	case hir.Continue:
		return hir.B(update, statement)
	case hir.While, hir.ForEach:
		return statement
	}
	clone := *statement
	clone.Body = continueWithUpdate(statement.Body, update)
	clone.Else = continueWithUpdate(statement.Else, update)
	clone.List = make([]*hir.Stmt, len(statement.List))
	for i, child := range statement.List {
		clone.List[i] = continueWithUpdate(child, update)
	}
	return &clone
}

// fileOfSymbol locates the source file that declares a module symbol.
func (l *lowerer) fileOfSymbol(sym *ast.Symbol) *ast.SourceFile {
	decl := sym.ValueDeclaration
	if decl == nil && len(sym.Declarations) > 0 {
		decl = sym.Declarations[0]
	}
	if decl == nil {
		return nil
	}
	return ast.GetSourceFileOfNode(decl)
}

func (l *lowerer) isNamespaceValue(n *ast.Node) bool { _, ok := l.namespaceRef(n); return ok }

// isHostProcessCall: a call statement whose callee chain is rooted at the
// Node global `process` (declared outside the translated sources).
func (l *lowerer) isHostProcessCall(n *ast.Node) bool {
	if n.Kind != ast.KindCallExpression {
		return false
	}
	x := n.AsCallExpression().Expression
	for x != nil && x.Kind == ast.KindPropertyAccessExpression {
		x = x.AsPropertyAccessExpression().Expression
	}
	if x == nil || x.Kind != ast.KindIdentifier || x.Text() != "process" {
		return false
	}
	sym := l.resolve(x)
	if sym == nil {
		return true
	}
	for _, d := range sym.Declarations {
		if f := ast.GetSourceFileOfNode(d); f != nil && !strings.HasSuffix(f.FileName(), ".d.ts") {
			return false
		}
	}
	return true
}

// mapEntriesForOf lowers `for (const [k, v] of map)`. A Map iterator is live:
// entries deleted before their visit are skipped (kept here by a has-check on
// a key snapshot) and entries added during the loop are visited, which a
// snapshot is not. So the loop must be certified by an enclosing override
// (Patterns.DenseCallbacks keyed by the loop header) to add no entries.
func (l *lowerer) mapEntriesForOf(n, pattern *ast.Node, x *hir.Expr) *hir.Stmt {
	f := n.AsForInOrOfStatement()
	header := l.file.Text()[scanner.GetTokenPosOfNode(n, l.file, false):f.Expression.End()] + ")"
	certified := false
	for parent := n; parent != nil && !certified; parent = parent.Parent {
		if e, ok := l.overrides[parent]; ok && e.Patterns != nil && e.Patterns.DenseCallbacks[header] {
			l.diagf(n, "note-override", "%s: %s", e.ID, e.Rationale)
			certified = true
		}
	}
	if !certified {
		l.diagf(n, "unsupported-statement", "for-of over a Map needs a certified loop that adds no entries")
		return nil
	}
	elements := pattern.AsBindingPattern().Elements.Nodes
	if len(elements) > 2 {
		l.diagf(n, "unsupported-statement", "Map entry destructuring takes at most two elements")
		return nil
	}
	keyT, valT := x.Type.Args[0], x.Type.Args[1]
	recv := l.tempInit(n, x.Type, x)
	l.serial++
	key := hir.V("k"+itoa(l.serial), keyT)
	l.push()
	l.declare(key.Name, keyT)
	var binds []*hir.Stmt
	for i, el := range elements {
		if el.Kind == ast.KindOmittedExpression {
			continue
		}
		name := el.Name()
		if name == nil || name.Kind != ast.KindIdentifier || el.Initializer() != nil || el.AsBindingElement().DotDotDotToken != nil {
			l.pop()
			l.diagf(el, "unsupported-statement", "Map entry destructuring needs plain identifiers")
			return nil
		}
		var value *hir.Expr = key
		typ := keyT
		if i == 1 {
			typ = valT
			value = &hir.Expr{Kind: hir.Narrow, Node: l.node(el), Type: valT, X: l.rtOp("map.get", recv, hir.T(hir.Optional, valT), key)}
			if valT.Kind == hir.Optional {
				value = l.rtOp("map.get", recv, valT, key)
			}
		}
		l.declare(name.Text(), typ)
		binds = append(binds, &hir.Stmt{Kind: hir.VarDecl, Node: l.node(el), Name: name.Text(), Type: typ, X: value})
	}
	body := l.scopeBlock(f.Statement)
	l.pop()
	if body == nil {
		return nil
	}
	visit := &hir.Stmt{Kind: hir.If, Node: l.node(n), X: l.rtOp("map.has", recv, hir.T(hir.Bool), key), Body: hir.B(append(binds, body)...)}
	return &hir.Stmt{Kind: hir.ForEach, Node: l.node(n), Name: key.Name, Type: keyT, X: l.rtOp("map.keys", recv, hir.T(hir.Array, keyT)), Body: hir.B(visit)}
}

// bindOverrideLocals binds each local an override reads to the source binding
// of that name in scope at n, so local renaming (shadowed names) reaches it
// like a lowered identifier. Names the override introduces stay unbound.
func (l *lowerer) bindOverrideLocals(n *ast.Node, s *hir.Stmt) {
	walkNumberStmt(s, func(*hir.Stmt) {}, func(e *hir.Expr) {
		if e.Kind != hir.Local || e.Name == "" {
			return
		}
		if _, bound := l.localSymbols[e]; bound {
			return
		}
		if sym := l.ck.ResolveName(e.Name, n, ast.SymbolFlagsValue, true); sym != nil {
			if l.localSymbols == nil {
				l.localSymbols = map[*hir.Expr]*ast.Symbol{}
			}
			l.localSymbols[e] = sym
		}
	})
}
