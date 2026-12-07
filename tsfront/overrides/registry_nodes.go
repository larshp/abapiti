package overrides

import "github.com/oisee/abapiti/hir"

// registryNodeChildren keeps AbstractNode's children as an array.
//
// Since 2.120.136 a node with exactly one child stores that child directly
// (`T | T[]`, a V8 memory optimization) and nodes without children share the
// frozen EMPTY array. Every read goes through getChildren, getFirstChild or
// getLastChild, which present the same sequence either way, and children is
// private, so the representation is not observable: storing an array always
// (the 2.120.56 representation) yields the same results. getChildren returns
// the stored array instead of a fresh one-element array for a single child;
// its result is readonly T[] and no caller retains or mutates it.
func registryNodeChildren() []Entry {
	node := hir.Type{Kind: hir.InterfaceRef, Name: "src/abap/nodes/_inode.ts.INode"}
	nodes := hir.T(hir.Array, node)
	i32 := hir.T(hir.I32)
	children := func() *hir.Expr {
		return &hir.Expr{Kind: hir.FieldGet, Name: "children", Type: nodes, X: &hir.Expr{Kind: hir.This, Type: hir.Ref("src/abap/nodes/_abstract_node.ts.AbstractNode")}}
	}
	get := func(at *hir.Expr) *hir.Expr {
		return &hir.Expr{Kind: hir.RuntimeOp, Op: "array.get", Type: hir.T(hir.Optional, node), X: children(), Args: []*hir.Expr{at}}
	}
	ret := func(x *hir.Expr) func() *hir.Stmt {
		return func() *hir.Stmt { return &hir.Stmt{Kind: hir.Return, X: x} }
	}
	return []Entry{
		{ID: "abaplint-node-children-array", Key: Key{"src/abap/nodes/_abstract_node.ts", "AbstractNode", "KindClassDeclaration"}, SHA256: "6a78f56aba8b4390bb62ab39b2a88fd6792b9a32ac9f5b275f759805eddd52db",
			Rationale: "children is private and read only through getChildren/getFirstChild/getLastChild, which present the same sequence whether one child is stored directly or in an array; an array is always kept (the 2.120.56 representation). EMPTY is a copy-on-write sentinel: each node starts with its own empty array",
			Patterns: &Patterns{
				Annotations: map[string]hir.Type{"T | T[]": nodes},
				Sentinels:   map[string]bool{"EMPTY": true},
				Statements: map[string]func() *hir.Stmt{
					"if (this.children === EMPTY) {\n      this.children = n;\n    } else if (Array.isArray(this.children)) {\n      this.children.push(n);\n    } else {\n      this.children = [this.children, n];\n    }": func() *hir.Stmt {
						return &hir.Stmt{Kind: hir.ExprStmt, X: &hir.Expr{Kind: hir.RuntimeOp, Op: "array.push", Type: i32, X: children(), Args: []*hir.Expr{hir.V("n", node)}}}
					},
					"if (children.length === 1) {\n      this.children = children[0];\n    } else {\n      // copy, input arrays are built via push() and carry over-allocated backing stores\n      this.children = children.length === 0 ? EMPTY as T[] : children.slice();\n    }": func() *hir.Stmt {
						return &hir.Stmt{Kind: hir.Assign, X: children(), Y: &hir.Expr{Kind: hir.RuntimeOp, Op: "array.slice0", Type: nodes, X: hir.V("children", nodes)}}
					},
					// Each getter reads the field directly.
					"const children = this.children;":                          func() *hir.Stmt { return hir.B() },
					"return Array.isArray(children) ? children : [children];":  ret(children()),
					"return Array.isArray(children) ? children[0] : children;": func() *hir.Stmt { return &hir.Stmt{Kind: hir.Return, X: get(hir.L(i32, 0))} },
					"return Array.isArray(children) ? children[children.length - 1] : children;": func() *hir.Stmt {
						last := &hir.Expr{Kind: hir.Binary, Op: "-", Type: i32, X: &hir.Expr{Kind: hir.RuntimeOp, Op: "array.length", Type: i32, X: children()}, Y: hir.L(i32, 1)}
						return &hir.Stmt{Kind: hir.Return, X: get(last)}
					},
				},
			}},
	}
}

// registryReadOnlyNodes rewrites isReadOnly without its mixed array.
//
// `definition ? [definition, ...keys] : [statement]` joins ExpressionNode[]
// and StatementNode[], which have no common lowered element type with
// findDirectTokenByText. The replacement asks the same nodes the same
// question in the same order and stops at the first READ token, exactly as
// Array.prototype.some does; findDirectTokenByText is a pure child scan.
func registryReadOnlyNodes() []Entry {
	b := hir.T(hir.Bool)
	i32 := hir.T(hir.I32)
	expression := hir.Ref("src/abap/nodes/expression_node.ts.ExpressionNode")
	token := hir.T(hir.Optional, hir.Ref("src/abap/1_lexer/tokens/abstract_token.ts.AbstractToken"))
	hasRead := func(node *hir.Expr) *hir.Expr {
		find := &hir.Expr{Kind: hir.VirtualCall, Name: "findDirectTokenByText", Type: token, X: node, Args: []*hir.Expr{hir.L(hir.T(hir.String), "READ")}}
		return &hir.Expr{Kind: hir.Unary, Op: "!", Type: b, X: &hir.Expr{Kind: hir.IsUndefined, Type: b, X: find}}
	}
	ret := func(x *hir.Expr) *hir.Stmt { return &hir.Stmt{Kind: hir.Return, X: x} }
	return []Entry{
		{ID: "abaplint-readonly-node-scan", Key: Key{"src/abap/4_file_information/abap_file_information_parser.ts", "ABAPFileInformationParser.isReadOnly", "KindMethodDeclaration"}, SHA256: "423f5aff53241ff1bcd1bcb568a4c0cd48dde6a9b3d65e337ebc25542f22af66",
			Rationale: "the mixed ExpressionNode[]/StatementNode[] candidate list is unrolled: the statement alone, or the DataDefinition then each TypeTableKey in findAllExpressions order, each tested with the pure findDirectTokenByText(\"READ\") and stopping at the first hit, as some() does",
			Patterns: &Patterns{Statements: map[string]func() *hir.Stmt{
				"const nodes = definition ? [definition, ...definition.findAllExpressions(Expressions.TypeTableKey)] : [statement];": func() *hir.Stmt { return hir.B() },
				"return nodes.some(node => node.findDirectTokenByText(\"READ\") !== undefined);": func() *hir.Stmt {
					optional := hir.V("definition", hir.T(hir.Optional, expression))
					definition := &hir.Expr{Kind: hir.Narrow, Type: expression, X: hir.V("definition", hir.T(hir.Optional, expression))}
					keys := hir.V("abapiti_keys", hir.T(hir.Array, expression))
					index := hir.V("abapiti_index", i32)
					all := &hir.Expr{Kind: hir.VirtualCall, Name: "findAllExpressions", Type: keys.Type, X: definition, Args: []*hir.Expr{{Kind: hir.ClassOf, Owner: "src/abap/2_statements/expressions/type_table_key.ts.TypeTableKey", Type: hir.T(hir.ClassValue)}}}
					key := &hir.Expr{Kind: hir.Narrow, Type: expression, X: &hir.Expr{Kind: hir.RuntimeOp, Op: "array.get", Type: hir.T(hir.Optional, expression), X: keys, Args: []*hir.Expr{index}}}
					return hir.B(
						&hir.Stmt{Kind: hir.If, X: &hir.Expr{Kind: hir.IsUndefined, Type: b, X: optional}, Body: hir.B(ret(hasRead(hir.V("statement", hir.Ref("src/abap/nodes/statement_node.ts.StatementNode")))))},
						&hir.Stmt{Kind: hir.If, X: hasRead(definition), Body: hir.B(ret(hir.L(b, true)))},
						&hir.Stmt{Kind: hir.VarDecl, Name: keys.Name, Type: keys.Type, X: all},
						&hir.Stmt{Kind: hir.VarDecl, Name: index.Name, Type: i32, X: hir.L(i32, 0)},
						&hir.Stmt{Kind: hir.While, X: &hir.Expr{Kind: hir.Binary, Op: "<", Type: b, X: index, Y: &hir.Expr{Kind: hir.RuntimeOp, Op: "array.length", Type: i32, X: keys}}, Body: hir.B(
							&hir.Stmt{Kind: hir.If, X: hasRead(key), Body: hir.B(ret(hir.L(b, true)))},
							&hir.Stmt{Kind: hir.Assign, X: index, Y: &hir.Expr{Kind: hir.Binary, Op: "+", Type: i32, X: index, Y: hir.L(i32, 1)}},
						)},
						ret(hir.L(b, false)),
					)
				},
			}}},
	}
}

// registryCloneTypeData builds cloneType's renamed type data as AbstractTypeData.
//
// `{...type.getAbstractTypeData(), qualifiedName, ddicName: undefined}` has a
// fresh checker type, so it lowers to a synthesized shape that is not
// assignable to the AbstractTypeData constructor parameters it is passed to.
// The replacement builds an AbstractTypeData with the same field values: each
// field copied from the source data (absent when the data is undefined),
// qualifiedName from the parameter and ddicName undefined. AbstractTypeData is
// read only through optional field reads, so present-but-undefined keys are
// not observed.
func registryCloneTypeData() []Entry {
	data := hir.Ref("src/abap/types/basic/_abstract_type.ts.AbstractTypeData")
	optional := func(t hir.Type) hir.Type { return hir.T(hir.Optional, t) }
	str := optional(hir.T(hir.String))
	b := hir.T(hir.Bool)
	return []Entry{
		{ID: "abaplint-clone-type-data", Key: Key{"src/abap/types/basic/_clone_type.ts", "cloneType", "KindFunctionDeclaration"}, SHA256: "b34a49d6a0d260893d2b497e0acf3d9f7ca25ac090c65fe131d81026d895b221",
			Rationale: "the spread literal is rebuilt as AbstractTypeData with the same field values: source fields copied (absent when the source data is undefined), qualifiedName from the parameter, ddicName undefined; the data is only read through optional field reads",
			Patterns: &Patterns{Statements: map[string]func() *hir.Stmt{
				"const data = {...type.getAbstractTypeData(), qualifiedName, ddicName: undefined};": func() *hir.Stmt {
					source := hir.V("abapiti_source", optional(data))
					field := func(name string, t hir.Type) *hir.Expr {
						read := &hir.Expr{Kind: hir.FieldGet, Name: name, Type: t, X: &hir.Expr{Kind: hir.Narrow, Type: data, X: hir.V(source.Name, source.Type)}}
						return &hir.Expr{Kind: hir.Conditional, Type: t, X: &hir.Expr{Kind: hir.IsUndefined, Type: b, X: hir.V(source.Name, source.Type)}, Y: &hir.Expr{Kind: hir.Lit, Type: t}, Z: read}
					}
					get := &hir.Expr{Kind: hir.VirtualCall, Name: "getAbstractTypeData", Type: source.Type, X: hir.V("type", hir.Ref("src/abap/types/basic/_abstract_type.ts.AbstractType"))}
					build := &hir.Expr{Kind: hir.New, Type: data, Args: []*hir.Expr{
						hir.V("qualifiedName", str),
						field("conversionExit", str),
						field("derivedFromConstant", optional(b)),
						{Kind: hir.Lit, Type: str},
						field("RTTIName", str),
						field("description", str),
					}}
					return hir.B(
						&hir.Stmt{Kind: hir.VarDecl, Name: source.Name, Type: source.Type, X: get},
						&hir.Stmt{Kind: hir.VarDecl, Name: "data", Type: data, X: build},
					)
				},
			}}},
	}
}

// registryReleaseText formats releaseText's "major.minor" from the digits.
//
// The return runs after `release.op !== null`. Every ABAPRelease is a row of
// the frozen release table, whose op values are integers from 100 to 999 (or
// null). String(op) is then its decimal digits: without the last two they are
// Math.floor(op / 100), and the last two are op % 100 padded to two digits,
// so the text is built without arithmetic. Fewer than three digits trap.
func registryReleaseText() []Entry {
	i32 := hir.T(hir.I32)
	str := hir.T(hir.String)
	b := hir.T(hir.Bool)
	return []Entry{
		{ID: "abaplint-release-text-remainder", Key: Key{"src/version.ts", "releaseText", "KindFunctionDeclaration"}, SHA256: "617622da35662c86c1f58520eb4d4439d975aaa325779444f5799d12eb1c446a",
			Rationale: "op is an integral release number from 100 to 999 in the frozen release table (null excluded by the guard); String(op) without its last two digits is Math.floor(op / 100) and the last two are op % 100 padded to two digits; fewer than three digits trap",
			Patterns: &Patterns{Statements: map[string]func() *hir.Stmt{
				`return Math.floor(release.op / 100) + "." + String(release.op % 100).padStart(2, "0");`: func() *hir.Stmt {
					release := hir.V("release", hir.Ref("src/version.ts.ABAPRelease"))
					op := &hir.Expr{Kind: hir.FieldGet, Name: "op", Type: hir.T(hir.Dynamic), X: release}
					digits := hir.V("abapiti_digits", str)
					length := func() *hir.Expr { return &hir.Expr{Kind: hir.RuntimeOp, Op: "string.length", Type: i32, X: digits} }
					split := func() *hir.Expr {
						return &hir.Expr{Kind: hir.Binary, Op: "-", Type: i32, X: length(), Y: hir.L(i32, 2)}
					}
					major := &hir.Expr{Kind: hir.RuntimeOp, Op: "string.slice", Type: str, X: digits, Args: []*hir.Expr{hir.L(i32, 0), split()}}
					minor := &hir.Expr{Kind: hir.RuntimeOp, Op: "string.slice", Type: str, X: digits, Args: []*hir.Expr{split(), length()}}
					concat := func(x, y *hir.Expr) *hir.Expr {
						return &hir.Expr{Kind: hir.RuntimeOp, Op: "string.concat", Type: str, X: x, Args: []*hir.Expr{y}}
					}
					return hir.B(
						&hir.Stmt{Kind: hir.VarDecl, Name: digits.Name, Type: str, X: &hir.Expr{Kind: hir.RuntimeOp, Op: "dynamic.toString", Type: str, X: op}},
						&hir.Stmt{Kind: hir.If, X: &hir.Expr{Kind: hir.Binary, Op: "<", Type: b, X: length(), Y: hir.L(i32, 3)}, Body: hir.B(
							&hir.Stmt{Kind: hir.Trap, Name: "src/version.ts:195"},
						)},
						&hir.Stmt{Kind: hir.Return, X: concat(concat(major, hir.L(str, ".")), minor)},
					)
				},
			}}},
	}
}

// registryForbiddenStatement types ForbiddenStatement's maps by class value.
//
// Both maps hold statement classes typed `unknown`: the values of the
// Statements namespace, and the keys compared with `s.get().constructor`.
// Map keys compare classes by identity, which ClassValue keys preserve.
func registryForbiddenStatement() []Entry {
	reason := "every `unknown` in the class is a statement class: a Statements namespace value or a statement's constructor; Map keys compare class identity, as ClassValue keys do"
	return []Entry{
		{ID: "abaplint-forbidden-statement-classes", Key: Key{"src/rules/forbidden_statement.ts", "ForbiddenStatement", "KindClassDeclaration"}, SHA256: "9af9a6cfb55377b08392fc532c0f3aa130e4dbb63d06f2b7481b0c55cea1920a",
			Rationale: reason, Types: map[string]hir.Type{"forbidden": hir.T(hir.OrderedMap, hir.T(hir.ClassValue), hir.T(hir.String))}},
		{ID: "abaplint-forbidden-statement-field", Key: Key{"src/rules/forbidden_statement.ts", "ForbiddenStatement.forbidden", "KindPropertyDeclaration"}, SHA256: "4a55e0de939117805426ebdcf514514a9c721fe606e7a0e9957b332bb67247f1",
			Rationale: reason, Patterns: &Patterns{Annotations: map[string]hir.Type{"unknown": hir.T(hir.ClassValue)}}},
		{ID: "abaplint-forbidden-statement-config", Key: Key{"src/rules/forbidden_statement.ts", "ForbiddenStatement.setConfig", "KindMethodDeclaration"}, SHA256: "e3cd2d7980060340f9fbae9554c754a18ff3105d46c8197320b70c288c840a23",
			Rationale: reason, Patterns: &Patterns{Annotations: map[string]hir.Type{"unknown": hir.T(hir.ClassValue)}}},
	}
}

// registryMacroArguments substitutes macro arguments literally.
//
// search is "&" followed by decimal digits, which contain no RegExp
// metacharacters, so the global RegExp matches exactly the literal
// occurrences, left to right and without overlap. The function replacement
// inserts input verbatim ($ patterns are not expanded), which is what a
// literal replaceAll does. The RegExp is then unused.
func registryMacroArguments() []Entry {
	str := hir.T(hir.String)
	return []Entry{
		{ID: "abaplint-macro-argument-replace", Key: Key{"src/abap/2_statements/expand_macros.ts", "ExpandMacros.expandContents", "KindMethodDeclaration"}, SHA256: "40d9bca3560d2c215c1d2ec6d04368e51fd290f040c417ddf86edbc98b05e9cc",
			Rationale: "search is \"&\" plus decimal digits, free of RegExp metacharacters, so the global RegExp matches its literal occurrences; the function replacement inserts input verbatim, as a literal replaceAll does",
			Patterns: &Patterns{Statements: map[string]func() *hir.Stmt{
				`const reg = new RegExp(search, "g");`: func() *hir.Stmt { return hir.B() },
				"str = str.replace(reg, () => input);": func() *hir.Stmt {
					text := hir.V("str", str)
					return &hir.Stmt{Kind: hir.Assign, X: text, Y: &hir.Expr{Kind: hir.RuntimeOp, Op: "string.replaceAll", Type: str, X: hir.V("str", str), Args: []*hir.Expr{hir.V("search", str), hir.V("input", str)}}}
				},
			}}},
	}
}
