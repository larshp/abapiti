package tsfront

import (
	"strings"

	"github.com/oisee/abapiti/hir"
	"github.com/oisee/abapiti/internal/tsgo/ast"
)

// replacePart is one piece of a String.prototype.replace template: literal
// text, or capture group (0 for `$&`).
type replacePart struct {
	text  string
	group int
}

// parseReplaceTemplate splits a GetSubstitution template into literal text and
// group references. Only `$$`, `$&` and one-digit `$1`..`$9` within the
// pattern's group count are accepted; `$“, `$'`, `$<name>` and two-digit
// references refuse. A `$` followed by anything else is literal, as in JS.
func parseReplaceTemplate(t string, groups int) ([]replacePart, bool) {
	var parts []replacePart
	var lit strings.Builder
	flush := func() {
		if lit.Len() > 0 {
			parts = append(parts, replacePart{text: lit.String(), group: -1})
			lit.Reset()
		}
	}
	for i := 0; i < len(t); i++ {
		if t[i] != '$' || i+1 >= len(t) {
			lit.WriteByte(t[i])
			continue
		}
		c := t[i+1]
		switch {
		case c == '$':
			// Not used by the pinned upstream: refused (critic-r1).
			return nil, false
		case c == '&':
			flush()
			parts = append(parts, replacePart{group: 0})
			i++
		case c == '`' || c == '\'' || c == '<':
			return nil, false
		case c >= '0' && c <= '9':
			if i+2 < len(t) && t[i+2] >= '0' && t[i+2] <= '9' {
				return nil, false
			}
			n := int(c - '0')
			if n == 0 || n > groups {
				// `$0` and out-of-range references (literal text in JS) are
				// not used by the pinned upstream: refused (critic-r1).
				return nil, false
			}
			flush()
			parts = append(parts, replacePart{group: n})
			i++
		default:
			lit.WriteByte('$')
		}
	}
	flush()
	return parts, true
}

// regexGroupCount counts capturing groups in a regex literal source.
func regexGroupCount(pattern string) int {
	n, class := 0, false
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '[':
			class = true
		case ']':
			class = false
		case '(':
			if !class && !(i+1 < len(pattern) && pattern[i+1] == '?') {
				n++
			}
		}
	}
	return n
}

// replaceTemplateCall lowers s.replace(/re/g, "template with $&/$n").
func (l *lowerer) replaceTemplateCall(n *ast.Node, recv *hir.Expr, args []*ast.Node) (*hir.Expr, bool) {
	if args[0].Kind != ast.KindRegularExpressionLiteral {
		return nil, false
	}
	text := args[0].Text()
	slash := strings.LastIndex(text[1:], "/")
	if slash < 0 || !strings.Contains(text[2+slash:], "g") || strings.ContainsAny(text[2+slash:], "uy") {
		return nil, false
	}
	// Text() of a string literal is its cooked value.
	parts, ok := parseReplaceTemplate(args[1].Text(), regexGroupCount(text[1:1+slash]))
	if !ok {
		l.diagf(args[1], "unsupported-regex", "replace template with $$, $`, $', $<name>, $0, two-digit or out-of-range groups is not lowered")
		return nil, true
	}
	pattern := l.regexLiteral(args[0])
	if pattern == nil {
		return nil, true
	}
	str := hir.T(hir.String)
	l.diagf(n, "note-regex-template", "global replace with a $-template lowered to an exec loop")
	return l.regexReplaceLoop(n, recv, pattern, false, func(whole *hir.Expr, group func(int) *hir.Expr) ([]*hir.Stmt, *hir.Expr) {
		replacement := hir.L(str, "")
		for _, p := range parts {
			var piece *hir.Expr
			switch {
			case p.group < 0:
				piece = hir.L(str, p.text)
			case p.group == 0:
				piece = whole
			default:
				piece = group(p.group)
			}
			replacement = l.rtOp("string.concat", replacement, str, piece)
		}
		return nil, replacement
	}), true
}

// replaceCallbackCall lowers s.replace(re, cb) for a RegExp value and an
// inline callback taking at most the matched text. A literal regex must be
// global; a dynamic one is checked at run time and a non-global one traps
// (its match index is not available to the loop).
func (l *lowerer) replaceCallbackCall(n *ast.Node, recv *hir.Expr, args []*ast.Node) (*hir.Expr, bool) {
	cb := args[1]
	if cb.Kind != ast.KindArrowFunction && cb.Kind != ast.KindFunctionExpression {
		return nil, false
	}
	if len(cb.Parameters()) > 1 {
		l.diagf(cb, "unsupported-callback", "replace callbacks with capture, offset or string parameters are not lowered")
		return nil, true
	}
	var pattern *hir.Expr
	dynamic := true
	if args[0].Kind == ast.KindRegularExpressionLiteral {
		text := args[0].Text()
		slash := strings.LastIndex(text[1:], "/")
		if slash < 0 || !strings.Contains(text[2+slash:], "g") || strings.ContainsAny(text[2+slash:], "uy") {
			return nil, false
		}
		pattern = l.regexLiteral(args[0])
		dynamic = false
	} else {
		pattern = l.expr(args[0])
		if pattern != nil && pattern.Type.Kind != hir.RegExp {
			return nil, false
		}
	}
	if pattern == nil {
		return nil, true
	}
	str := hir.T(hir.String)
	var failed bool
	x := l.regexReplaceLoop(n, recv, pattern, dynamic, func(whole *hir.Expr, _ func(int) *hir.Expr) ([]*hir.Stmt, *hir.Expr) {
		body, names, ok := l.callbackBody(n, cb, str)
		if !ok || body == nil {
			failed = true
			return nil, hir.L(str, "")
		}
		if body.Type.Kind != hir.String {
			l.diagf(cb, "unsupported-callback", "replace callback must return a string, got %s", body.Type)
			failed = true
			return nil, hir.L(str, "")
		}
		return []*hir.Stmt{{Kind: hir.VarDecl, Node: l.node(cb), Name: names[0], Type: str, X: whole}}, body
	})
	if failed {
		return nil, true
	}
	l.diagf(n, "note-regex-callback", "global replace with an inline callback lowered to an exec loop")
	return x, true
}

// regexReplaceLoop builds RegExp.prototype[@@replace] for a global,
// non-unicode, non-sticky regex: lastIndex starts at 0; each match appends the
// text since the previous match and its replacement; the match start is
// lastIndex minus the match length; an empty match advances lastIndex by one
// code unit. checkGlobal reads the flags at run time and traps unless global.
func (l *lowerer) regexReplaceLoop(n *ast.Node, recv, pattern *hir.Expr, checkGlobal bool, replace func(whole *hir.Expr, group func(int) *hir.Expr) ([]*hir.Stmt, *hir.Expr)) *hir.Expr {
	str, num, b := hir.T(hir.String), hir.T(hir.Number), hir.T(hir.Bool)
	arr := hir.T(hir.Array, str)
	bin := func(op string, x, y *hir.Expr, t hir.Type) *hir.Expr {
		return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: op, Type: t, X: x, Y: y}
	}
	assign := func(x, y *hir.Expr) *hir.Stmt { return &hir.Stmt{Kind: hir.Assign, Node: l.node(n), X: x, Y: y} }
	s := l.tempInit(n, str, recv)
	re := l.tempInit(n, hir.T(hir.RegExp), pattern)
	if checkGlobal {
		// flags = String(re).slice(re.source.length + 2): "/" source "/" flags.
		flags := l.rtOp("string.slice", l.rtOp("regexp.toString", re, str), str,
			bin("+", l.rtOp("string.length", l.rtOp("regexp.source", re, str), num), hir.L(num, float64(2)), num),
			l.rtOp("string.length", l.rtOp("regexp.toString", re, str), num))
		global := bin(">=", l.rtOp("string.indexOf", flags, num, hir.L(str, "g")), hir.L(num, float64(0)), b)
		bad := bin("||", &hir.Expr{Kind: hir.Unary, Op: "!", Type: b, X: global},
			bin("||", bin(">=", l.rtOp("string.indexOf", flags, num, hir.L(str, "u")), hir.L(num, float64(0)), b),
				bin(">=", l.rtOp("string.indexOf", flags, num, hir.L(str, "y")), hir.L(num, float64(0)), b), b), b)
		l.pendStmt(&hir.Stmt{Kind: hir.If, Node: l.node(n), X: bad, Body: hir.B(&hir.Stmt{Kind: hir.Trap, Node: l.node(n), Name: l.trapLocation(n)})})
	}
	l.pendStmt(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("regexp.setLastIndex", re, hir.T(hir.Void), hir.L(num, float64(0)))})
	out := l.tempInit(n, str, hir.L(str, ""))
	last := l.tempInit(n, num, hir.L(num, float64(0)))
	match := l.tempInit(n, hir.T(hir.Optional, arr), &hir.Expr{Kind: hir.Lit, Type: hir.T(hir.Optional, arr)})
	whole := l.tempInit(n, str, hir.L(str, ""))
	end := l.tempInit(n, num, hir.L(num, float64(0)))
	present := &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: arr, X: match}
	group := func(k int) *hir.Expr {
		// An unmatched group substitutes the empty string.
		v := l.rtOp("array.get", present, hir.T(hir.Optional, str), hir.L(num, float64(k)))
		return &hir.Expr{Kind: hir.Conditional, Type: str, X: &hir.Expr{Kind: hir.IsUndefined, Type: b, X: v}, Y: hir.L(str, ""), Z: &hir.Expr{Kind: hir.Narrow, Type: str, X: v}}
	}
	// The replacement runs after the match is recorded; its prerequisites
	// (an inlined callback's statements) stay inside the loop body.
	saved := l.pend
	l.pend = nil
	pre, replacement := replace(whole, group)
	pre = append(pre, l.pend...)
	l.pend = saved
	start := bin("-", end, l.rtOp("string.length", whole, num), num)
	l.serial++
	value := hir.V("t"+itoa(l.serial), str)
	l.declare(value.Name, str)
	stmts := []*hir.Stmt{
		assign(match, l.rtOp("regexp.exec", re, hir.T(hir.Optional, arr), s)),
		{Kind: hir.If, Node: l.node(n), X: &hir.Expr{Kind: hir.IsUndefined, Type: b, X: match}, Body: hir.B(&hir.Stmt{Kind: hir.Break, Node: l.node(n)})},
		assign(whole, group(0)),
		assign(end, l.rtOp("regexp.lastIndex", re, num)),
	}
	stmts = append(stmts, pre...)
	stmts = append(stmts,
		&hir.Stmt{Kind: hir.VarDecl, Node: l.node(n), Name: value.Name, Type: str, X: replacement},
		assign(out, l.rtOp("string.concat", out, str, l.rtOp("string.concat", l.rtOp("string.slice", s, str, last, start), str, value))),
		assign(last, end),
		&hir.Stmt{Kind: hir.If, Node: l.node(n), X: bin("==", l.rtOp("string.length", whole, num), hir.L(num, float64(0)), b),
			Body: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("regexp.setLastIndex", re, hir.T(hir.Void), bin("+", end, hir.L(num, float64(1)), num))})},
	)
	l.pendStmt(&hir.Stmt{Kind: hir.While, Node: l.node(n), X: hir.L(b, true), Body: hir.B(stmts...)})
	return l.rtOp("string.concat", out, str, l.rtOp("string.slice", s, str, last, l.rtOp("string.length", s, num)))
}

// spliceItems lowers arr.splice(start, deleteCount, a, b, ...): every
// argument is evaluated first; splice3 removes and inserts a at the actual
// start, then each further item is inserted after its predecessor. The
// actual start is computed once from the original length like
// Array.prototype.splice: negative counts from the end, then clamp to
// [0, length].
func (l *lowerer) spliceItems(n *ast.Node, recv *hir.Expr, args []*ast.Node) *hir.Expr {
	num, b := hir.T(hir.Number), hir.T(hir.Bool)
	elem := recv.Type.Args[0]
	recv = l.tempInit(n, recv.Type, recv)
	values := make([]*hir.Expr, len(args))
	for i, arg := range args {
		if arg.Kind == ast.KindSpreadElement {
			l.diagf(arg, "unsupported-call", "splice with spread arguments is not lowered")
			return nil
		}
		x := l.expr(arg)
		if x == nil {
			return nil
		}
		t := num
		if i >= 2 {
			t = elem
		}
		values[i] = l.tempInit(arg, t, l.coerce(x, t))
	}
	bin := func(op string, x, y *hir.Expr, t hir.Type) *hir.Expr {
		return &hir.Expr{Kind: hir.Binary, Node: l.node(n), Op: op, Type: t, X: x, Y: y}
	}
	length := l.rtOp("array.length", recv, num)
	start := values[0]
	fromEnd := bin("+", length, start, num)
	actual := l.tempInit(n, num, &hir.Expr{Kind: hir.Conditional, Type: num,
		X: bin("<", start, hir.L(num, float64(0)), b),
		Y: &hir.Expr{Kind: hir.Conditional, Type: num, X: bin("<", fromEnd, hir.L(num, float64(0)), b), Y: hir.L(num, float64(0)), Z: fromEnd},
		Z: &hir.Expr{Kind: hir.Conditional, Type: num, X: bin(">", start, length, b), Y: length, Z: start}})
	removed := l.tempInit(n, recv.Type, l.rtOp("array.splice3", recv, recv.Type, actual, values[1], values[2]))
	for i, v := range values[3:] {
		at := bin("+", actual, hir.L(num, float64(i+1)), num)
		l.pendStmt(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("array.splice3", recv, recv.Type, at, hir.L(num, float64(0)), v)})
	}
	return removed
}

// mapFromIterable lowers new Map(entries) for an array literal of [k, v]
// pairs, another Map (a copy) or an array of [k, v] tuples. Entries are set in
// order, so a repeated key keeps its first position and its last value.
func (l *lowerer) mapFromIterable(n, arg *ast.Node) *hir.Expr {
	k, ok1 := l.typeArgAt(n, 0)
	v, ok2 := l.typeArgAt(n, 1)
	if !ok1 || !ok2 {
		return nil
	}
	typ := hir.T(hir.OrderedMap, k, v)
	set := func(m, key, value *hir.Expr) {
		l.pendStmt(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("map.set", m, typ, l.coerce(key, k), l.coerce(value, v))})
	}
	if arg.Kind == ast.KindArrayLiteralExpression {
		m := l.tempInit(n, typ, &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ})
		for _, el := range arg.AsArrayLiteralExpression().Elements.Nodes {
			if el.Kind != ast.KindArrayLiteralExpression || len(el.AsArrayLiteralExpression().Elements.Nodes) != 2 {
				l.diagf(el, "unsupported-new", "new Map entries must be [key, value] literals")
				return nil
			}
			pair := el.AsArrayLiteralExpression().Elements.Nodes
			saved := l.hint
			l.hint = k
			key := l.expr(pair[0])
			l.hint = v
			value := l.expr(pair[1])
			l.hint = saved
			if key == nil || value == nil {
				return nil
			}
			set(m, key, value)
		}
		l.diagf(n, "note-map-entries", "new Map([[k, v], ...]) lowered to ordered sets")
		return m
	}
	// The checker types an entries argument as [K, V][] from the Map
	// constructor's context; give that tuple array to the lowering.
	saved := l.hint
	l.hint = hir.Type{}
	before := len(l.diags)
	if mapped := l.mapCheckerType(arg, l.ck.GetTypeAtLocation(arg)); len(l.diags) == before && mapped.Kind == hir.Array {
		l.hint = mapped
	}
	l.diags = l.diags[:before]
	a := l.expr(arg)
	l.hint = saved
	if a == nil {
		return nil
	}
	switch {
	case a.Type.Kind == hir.OrderedMap:
		src := l.tempInit(n, a.Type, a)
		m := l.tempInit(n, typ, &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ})
		l.serial++
		key := hir.V("k"+itoa(l.serial), a.Type.Args[0])
		value := l.rtOp("map.get", src, hir.T(hir.Optional, a.Type.Args[1]), key)
		if a.Type.Args[1].Kind != hir.Optional {
			value = &hir.Expr{Kind: hir.Narrow, Node: l.node(n), Type: a.Type.Args[1], X: value}
		}
		l.pendStmt(&hir.Stmt{Kind: hir.ForEach, Node: l.node(n), Name: key.Name, Type: key.Type, X: l.rtOp("map.keys", src, hir.T(hir.Array, key.Type)),
			Body: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("map.set", m, typ, l.coerce(key, k), l.coerce(value, v))})})
		l.diagf(n, "note-map-copy", "new Map(map) lowered to a copy")
		return m
	case a.Type.Kind == hir.Array && a.Type.Args[0].Kind == hir.ClassRef && strings.HasPrefix(a.Type.Args[0].Name, "tuple."):
		row := a.Type.Args[0]
		var f0, f1 hir.Type
		for _, c := range l.out.Classes {
			if c.Name == row.Name && len(c.Fields) == 2 {
				f0, f1 = c.Fields[0].Type, c.Fields[1].Type
			}
		}
		if f0.Kind == "" {
			break
		}
		src := l.tempInit(n, a.Type, a)
		m := l.tempInit(n, typ, &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ})
		l.serial++
		r := hir.V("e"+itoa(l.serial), row)
		l.pendStmt(&hir.Stmt{Kind: hir.ForEach, Node: l.node(n), Name: r.Name, Type: row, X: src,
			Body: hir.B(&hir.Stmt{Kind: hir.ExprStmt, Node: l.node(n), X: l.rtOp("map.set", m, typ,
				l.coerce(&hir.Expr{Kind: hir.FieldGet, Node: l.node(n), Name: "f0", Type: f0, X: r}, k),
				l.coerce(&hir.Expr{Kind: hir.FieldGet, Node: l.node(n), Name: "f1", Type: f1, X: r}, v))})})
		l.diagf(n, "note-map-entries", "new Map(pairs) lowered to ordered sets")
		return m
	}
	l.diagf(n, "unsupported-new", "new Map from %s is not lowered", a.Type)
	return nil
}
