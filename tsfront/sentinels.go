package tsfront

import (
	"github.com/oisee/abapiti/hir"
	"github.com/oisee/abapiti/internal/tsgo/ast"
)

// Reviewed copy-on-write sentinels (overrides.Patterns.Sentinels). A module
// constant such as `const EMPTY: unknown = Object.freeze({})` is shared by
// every instance until its first write replaces it. Each instance owning a
// fresh empty container from the start is observably the same provided the
// container is written only through the guarded setters, which the override
// certifies. `EMPTY as T` then allocates an empty T, `c === EMPTY` is false,
// and the constant itself is not lowered: any other read stays unsupported.

// sentinelIdentifier reports whether n (parentheses skipped) names a reviewed
// sentinel of an enclosing override.
func (l *lowerer) sentinelIdentifier(n *ast.Node) bool {
	for n != nil && n.Kind == ast.KindParenthesizedExpression {
		n = n.Expression()
	}
	if n == nil || n.Kind != ast.KindIdentifier {
		return false
	}
	name := n.Text()
	for parent := n.Parent; parent != nil; parent = parent.Parent {
		if e, ok := l.overrides[parent]; ok && e.Patterns != nil && e.Patterns.Sentinels[name] {
			return l.sentinelDeclaration(name)
		}
	}
	return false
}

// sentinelDeclaration reports whether name is a reviewed sentinel of the
// current file: a top-level const of an override keyed in this file.
func (l *lowerer) sentinelDeclaration(name string) bool {
	rel := l.relFile(l.file)
	for _, e := range l.overrides {
		if e.Key.File == rel && e.Patterns != nil && e.Patterns.Sentinels[name] {
			return true
		}
	}
	return false
}

// sentinelExpr lowers the two certified uses of a sentinel.
func (l *lowerer) sentinelExpr(n *ast.Node) (*hir.Expr, bool) {
	if n == nil {
		return nil, false
	}
	switch n.Kind {
	case ast.KindAsExpression:
		if !l.sentinelIdentifier(n.Expression()) {
			return nil, false
		}
		typ := l.mapTypeNode(n.Type())
		switch typ.Kind {
		case hir.Array, hir.OrderedMap, hir.OrderedSet:
			l.diagf(n, "note-override", "copy-on-write sentinel: fresh empty %s", typ)
			return &hir.Expr{Kind: hir.New, Node: l.node(n), Type: typ}, true
		}
		l.diagf(n, "unsupported-expr", "copy-on-write sentinel cast to %s is not a container", typ)
		return nil, true
	case ast.KindBinaryExpression:
		b := n.AsBinaryExpression()
		var other *ast.Node
		switch {
		case l.sentinelIdentifier(b.Right):
			other = b.Left
		case l.sentinelIdentifier(b.Left):
			other = b.Right
		default:
			return nil, false
		}
		var equal bool
		switch b.OperatorToken.Kind {
		case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
			equal = true
		case ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken:
		default:
			return nil, false
		}
		// The compared container is never the sentinel. Its read is skipped,
		// so it must be a plain property path on `this`.
		if !thisPropertyPath(other) {
			l.diagf(n, "unsupported-expr", "copy-on-write sentinel compared with a non-path operand")
			return nil, true
		}
		return hir.L(hir.T(hir.Bool), !equal), true
	}
	return nil, false
}

func thisPropertyPath(n *ast.Node) bool {
	for n != nil {
		switch n.Kind {
		case ast.KindParenthesizedExpression, ast.KindPropertyAccessExpression:
			if n.Kind == ast.KindPropertyAccessExpression && n.AsPropertyAccessExpression().QuestionDotToken != nil {
				return false
			}
			n = n.Expression()
		case ast.KindThisKeyword:
			return true
		default:
			return false
		}
	}
	return false
}
