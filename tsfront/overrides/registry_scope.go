package overrides

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/oisee/abapiti/hir"
)

// Overrides for constructs 2.120.136 added on the executed zabapgit paths,
// which the pruned build (no function values, no Object.entries on nominal
// objects, assume-integer arithmetic) cannot lower as written.

func rtOp(op string, t hir.Type, x *hir.Expr, args ...*hir.Expr) *hir.Expr {
	return &hir.Expr{Kind: hir.RuntimeOp, Op: op, Type: t, X: x, Args: args}
}

func binary(op string, t hir.Type, x, y *hir.Expr) *hir.Expr {
	return &hir.Expr{Kind: hir.Binary, Op: op, Type: t, X: x, Y: y}
}

func some(x *hir.Expr) *hir.Expr {
	t := hir.T(hir.Optional, x.Type)
	return &hir.Expr{Kind: hir.Conditional, Type: t, X: hir.L(hir.T(hir.Bool), true), Y: x, Z: &hir.Expr{Kind: hir.Lit, Type: t}}
}

// unionName is the HIR name of the interface a union of the given
// declarations lowers to.
func unionName(names ...string) string {
	key := strings.Join(names, "|")
	return fmt.Sprintf("union.%x", sha256.Sum256([]byte(key)))
}

// registryAllReferences types ObjectAnalysis.allReferences' iterator result.
//
// The method is outside every executed workload; only its signature is
// lowered, so the iterator needs a lowered type, not a precise one.
func registryAllReferences() []Entry {
	return []Entry{
		{ID: "abaplint-object-analysis-all-references", Key: Key{"src/rules/_procedure_analysis.ts", "ObjectAnalysis.allReferences", "KindMethodDeclaration"}, SHA256: "f1302e553a86e9f61740c21d4dad4636c4a972acc2c144c1ba01f3c9a1b864c4",
			Rationale: "allReferences is not executed by any workload; the Map entries iterator it returns is typed dynamic so the signature lowers, and its callers outside the closure are unaffected",
			Patterns:  &Patterns{Annotations: map[string]hir.Type{"IterableIterator<[string, IReference[]]>": hir.T(hir.Dynamic)}}},
	}
}

// registryConstantNumber lowers constantNumber's component lookup and digit
// conversion.
//
// A structured constant's value is a string-keyed record of component
// values, lowered as a boxed OrderedMap (typeof checked it is an object); the
// component is the first key equal to the name ignoring case, which
// Object.entries(value).find(...) selects in insertion order and map.keys
// visits in the same order. digits matches \d+ (at most the length of a
// character-like or numeric type, or an integer literal), so parsing it as a
// decimal integer is exact; a value outside I64 traps instead of rounding.
func registryConstantNumber() []Entry {
	str := hir.T(hir.String)
	dyn := hir.T(hir.Dynamic)
	i32 := hir.T(hir.I32)
	b := hir.T(hir.Bool)
	number := hir.T(hir.Number)
	return []Entry{
		{ID: "abaplint-constant-number", Key: Key{"src/abap/5_syntax/_constant_operand.ts", "constantNumber", "KindFunctionDeclaration"}, SHA256: "610e08320857e24b5d790a106e51c1f861964866db2dbc39f6e5521d363cfc61",
			Rationale: "the component value is the first record key equal to the name ignoring case, found by scanning the boxed record map's keys in insertion order as find() over Object.entries does; digits matches \\d+, so the decimal parse is exact and traps outside I64",
			Patterns: &Patterns{
				Statements: map[string]func() *hir.Stmt{
					"value = Object.entries(value).find(([key]) => key.toUpperCase() === name)?.[1];": func() *hir.Stmt {
						odyn := hir.T(hir.Optional, dyn)
						record := hir.T(hir.OrderedMap, str, str)
						value := hir.V("value", odyn)
						components := hir.V("abapiti_components", record)
						keys := hir.V("abapiti_keys", hir.T(hir.Array, str))
						index := hir.V("abapiti_index", i32)
						found := hir.V("abapiti_found", odyn)
						matched := hir.V("abapiti_matched", b)
						key := hir.V("abapiti_key", str)
						component := &hir.Expr{Kind: hir.Narrow, Type: str, X: rtOp("map.get", hir.T(hir.Optional, str), components, key)}
						return hir.B(
							&hir.Stmt{Kind: hir.VarDecl, Name: components.Name, Type: record, X: rtOp("dynamic.asRef", record, &hir.Expr{Kind: hir.Narrow, Type: dyn, X: hir.V("value", odyn)})},
							&hir.Stmt{Kind: hir.VarDecl, Name: keys.Name, Type: keys.Type, X: rtOp("map.keys", keys.Type, components)},
							&hir.Stmt{Kind: hir.VarDecl, Name: index.Name, Type: i32, X: hir.L(i32, 0)},
							&hir.Stmt{Kind: hir.VarDecl, Name: found.Name, Type: odyn, X: &hir.Expr{Kind: hir.Lit, Type: odyn}},
							&hir.Stmt{Kind: hir.VarDecl, Name: matched.Name, Type: b, X: hir.L(b, false)},
							&hir.Stmt{Kind: hir.While, X: binary("&&", b, &hir.Expr{Kind: hir.Unary, Op: "!", Type: b, X: matched}, binary("<", b, index, rtOp("array.length", i32, keys))), Body: hir.B(
								&hir.Stmt{Kind: hir.VarDecl, Name: key.Name, Type: str, X: &hir.Expr{Kind: hir.Narrow, Type: str, X: rtOp("array.get", hir.T(hir.Optional, str), keys, index)}},
								&hir.Stmt{Kind: hir.If, X: binary("==", b, rtOp("string.toUpperCase", str, key), hir.V("name", str)), Body: hir.B(
									&hir.Stmt{Kind: hir.Assign, X: found, Y: some(rtOp("dynamic.of", dyn, component))},
									&hir.Stmt{Kind: hir.Assign, X: matched, Y: hir.L(b, true)},
								)},
								&hir.Stmt{Kind: hir.Assign, X: index, Y: binary("+", i32, index, hir.L(i32, 1))},
							)},
							&hir.Stmt{Kind: hir.Assign, X: value, Y: found},
						)
					},
				},
				Expressions: map[string]func() *hir.Expr{
					"Number(digits)": func() *hir.Expr {
						digits := &hir.Expr{Kind: hir.Narrow, Type: str, X: hir.V("digits", hir.T(hir.Optional, str))}
						return &hir.Expr{Kind: hir.Narrow, Type: number, X: rtOp("string.parseInt10", hir.T(hir.Optional, number), digits)}
					},
				},
			}},
	}
}

// registryNumberType classifies an integer literal without a float.
//
// The literal is Integer's concatTokens(): an optional sign token and a \d+
// token, joined by at most one space. Without the space, the sign and the
// leading zeros, at most ten digits are parsed exactly (then negated for a
// minus sign); more than ten digits are outside the I range whatever their
// value, so a magnitude beyond it stands in for them.
func registryNumberType() []Entry {
	str := hir.T(hir.String)
	i32 := hir.T(hir.I32)
	b := hir.T(hir.Bool)
	number := hir.T(hir.Number)
	return []Entry{
		{ID: "abaplint-constant-number-type", Key: Key{"src/abap/5_syntax/expressions/constant.ts", "Constant.numberType", "KindMethodDeclaration"}, SHA256: "ff4832f3eff0e5d8e82a194e9952c5313f5e4b17a281dc778c59fa7a23a02648",
			Rationale: "the literal is an optional sign and \\d+ joined by one space; with the sign and leading zeros removed, up to ten digits parse exactly and more than ten are outside the I range, so the range test sees the same answer without a float conversion",
			Patterns: &Patterns{Statements: map[string]func() *hir.Stmt{
				`const value = Number(literal.replace(/\s/g, ""));`: func() *hir.Stmt {
					text := hir.V("abapiti_text", str)
					sign := hir.V("abapiti_sign", str)
					length := func() *hir.Expr { return rtOp("string.length", i32, text) }
					rest := func(from int) *hir.Stmt {
						return &hir.Stmt{Kind: hir.Assign, X: text, Y: rtOp("string.slice", str, text, hir.L(i32, from), length())}
					}
					starts := func(prefix string) *hir.Expr { return rtOp("string.startsWith", b, text, hir.L(str, prefix)) }
					value := func() *hir.Expr { return hir.V("value", number) }
					return hir.B(
						&hir.Stmt{Kind: hir.VarDecl, Name: text.Name, Type: str, X: rtOp("string.replaceAll", str, hir.V("literal", str), hir.L(str, " "), hir.L(str, ""))},
						&hir.Stmt{Kind: hir.VarDecl, Name: sign.Name, Type: str, X: hir.L(str, "")},
						&hir.Stmt{Kind: hir.If, X: binary("||", b, starts("-"), starts("+")), Body: hir.B(
							&hir.Stmt{Kind: hir.Assign, X: sign, Y: rtOp("string.charAt", str, text, hir.L(i32, 0))},
							rest(1),
						)},
						&hir.Stmt{Kind: hir.While, X: binary("&&", b, binary(">", b, length(), hir.L(i32, 1)), starts("0")), Body: hir.B(rest(1))},
						&hir.Stmt{Kind: hir.VarDecl, Name: "value", Type: number, X: hir.L(number, float64(10000000000))},
						&hir.Stmt{Kind: hir.If, X: binary("<=", b, length(), hir.L(i32, 10)), Body: hir.B(
							&hir.Stmt{Kind: hir.Assign, X: value(), Y: &hir.Expr{Kind: hir.Narrow, Type: number, X: rtOp("string.parseInt10", hir.T(hir.Optional, number), text)}},
						)},
						&hir.Stmt{Kind: hir.If, X: binary("==", b, sign, hir.L(str, "-")), Body: hir.B(
							&hir.Stmt{Kind: hir.Assign, X: value(), Y: &hir.Expr{Kind: hir.Unary, Op: "-", Type: number, X: value()}},
						)},
					)
				},
			}}},
	}
}

// registryLoopTableChange proves LoopTableChange.check's TableType cast.
func registryLoopTableChange() []Entry {
	return []Entry{
		{ID: "abaplint-checked-cast-LoopTableChange.check", Key: Key{"src/abap/5_syntax/_loop_table_change.ts", "LoopTableChange.check", "KindMethodDeclaration"}, SHA256: "e2d1a97fdb34439e51ae184f124efdb5abf79e764d41a1776b684085198641b0",
			Rationale: "found comes from findTable, which returns only identifiers whose getType() is a TableType; TypedIdentifier.getType is a plain field read, so the downcast is proven and ?= never raises",
			Patterns:  &Patterns{CheckedCasts: map[string]bool{"found.getType() as TableType": true}}},
	}
}

// registryMethodParamError reads the caught parse error's message.
//
// The pruned build catches only builtin.Error values (every lowered throw is
// an Error), so `e instanceof Error` holds and the message is read directly.
func registryMethodParamError() []Entry {
	return []Entry{
		{ID: "abaplint-method-param-error-message", Key: Key{"src/abap/5_syntax/expressions/method_param.ts", "MethodParam.runSyntax", "KindMethodDeclaration"}, SHA256: "fac44943f70b1541f2b6da2f8954c6bdac042834d87d721e1fdb2205423bdeb9",
			Rationale: "BasicTypes.parseType throws only Error instances and the catch payload lowers to builtin.Error, so `e instanceof Error` always holds and the message field is the result",
			Patterns: &Patterns{Expressions: map[string]func() *hir.Expr{
				"e instanceof Error ? e.message : String(e)": func() *hir.Expr {
					return &hir.Expr{Kind: hir.FieldGet, Name: "message", Type: hir.T(hir.String), X: hir.V("e", hir.Ref("builtin.Error"))}
				},
			}}},
	}
}

// registryAssignable calls the chosen assignability check directly.
//
// `assignable` is a function value: an arrow for a BuiltInMethod, else the
// bound isAssignableStrict. method is not reassigned and instanceof is pure,
// so testing it at each call picks the same function; the arrow's body is
// inlined with its default-free arguments.
func registryAssignable() []Entry {
	b := hir.T(hir.Bool)
	abstract := hir.Ref("src/abap/types/basic/_abstract_type.ts.AbstractType")
	expression := hir.Ref("src/abap/nodes/expression_node.ts.ExpressionNode")
	identifier := hir.Ref("src/abap/types/_typed_identifier.ts.TypedIdentifier")
	builtin := "src/abap/5_syntax/_builtin.ts.BuiltInMethod"
	methodType := hir.Type{Kind: hir.InterfaceRef, Name: unionName("src/abap/types/_method_definition.ts.IMethodDefinition", "src/abap/types/basic/void_type.ts.VoidType")}
	return []Entry{
		{ID: "abaplint-method-parameters-assignable", Key: Key{"src/abap/5_syntax/expressions/method_parameters.ts", "MethodParameters.checkExporting", "KindMethodDeclaration"}, SHA256: "f864ae81ded6eb0c2a125d665d269319fef67cdd071b0457e7a03885ecd68dd2",
			Rationale: "the function value is replaced by its call: method is not reassigned and instanceof is pure, so each call tests it and calls isAssignableBuiltin with acceptsCharacterLikeStructure() (the arrow's body) or isAssignableStrict with the default builtin=false (the bound method)",
			Patterns: &Patterns{
				Statements: map[string]func() *hir.Stmt{
					"const assignable = method instanceof BuiltInMethod\n      ? (source: AbstractType | undefined, target: AbstractType | undefined, node?: ExpressionNode) =>\n        typeUtils.isAssignableBuiltin(source, target, node, method.acceptsCharacterLikeStructure())\n      : typeUtils.isAssignableStrict.bind(typeUtils);": func() *hir.Stmt {
						return hir.B()
					},
				},
				Expressions: map[string]func() *hir.Expr{
					"assignable(item.sourceType, parameter.getType(), item.source)": func() *hir.Expr {
						item := hir.V("item", hir.Ref("src/abap/5_syntax/expressions/method_parameters.ts.IListItemS"))
						parameter := &hir.Expr{Kind: hir.Narrow, Type: identifier, X: hir.V("parameter", hir.T(hir.Optional, identifier))}
						args := func() []*hir.Expr {
							return []*hir.Expr{
								{Kind: hir.FieldGet, Name: "sourceType", Type: hir.T(hir.Optional, abstract), X: item},
								some(&hir.Expr{Kind: hir.VirtualCall, Name: "getType", Type: abstract, X: parameter}),
								some(&hir.Expr{Kind: hir.FieldGet, Name: "source", Type: expression, X: item}),
							}
						}
						method := hir.V("method", methodType)
						typeUtils := hir.V("typeUtils", hir.Ref("src/abap/5_syntax/_type_utils.ts.TypeUtils"))
						accepts := &hir.Expr{Kind: hir.VirtualCall, Name: "acceptsCharacterLikeStructure", Type: b, X: &hir.Expr{Kind: hir.Cast, Type: hir.Ref(builtin), X: method}}
						call := func(name string, last *hir.Expr) *hir.Expr {
							return &hir.Expr{Kind: hir.VirtualCall, Name: name, Type: b, X: typeUtils, Args: append(args(), last)}
						}
						return &hir.Expr{Kind: hir.Conditional, Type: b, X: &hir.Expr{Kind: hir.InstanceOf, Owner: builtin, Type: b, X: method},
							Y: call("isAssignableBuiltin", some(accepts)),
							Z: call("isAssignableStrict", some(hir.L(b, false)))}
					},
				},
			}},
	}
}

// registryObjectNamingCompile compiles ObjectNamingConf's patterns field by
// field.
//
// Object.entries visits the configuration's own enumerable keys; the lowered
// configuration is an ObjectNamingConf, whose string-valued keys other than
// patternKind and severity are the object type fields below (ignoreNames,
// ignorePatterns and exclude are arrays). patterns is only read with get, so
// insertion order is not observed.
func registryObjectNamingCompile() []Entry {
	str := hir.T(hir.String)
	ostr := hir.T(hir.Optional, str)
	b := hir.T(hir.Bool)
	fields := []string{"clas", "intf", "prog", "fugr", "tabl", "ttyp", "dtel", "doma", "msag", "tran", "enqu", "auth", "pinf", "idoc", "xslt", "ssfo", "ssst", "shlp", "sxci", "enhs", "enho", "cmod", "form", "sfpf", "sfpi", "aqqu", "aqsg", "aqbg", "suso", "sucu", "wdya", "wdyn"}
	return []Entry{
		{ID: "abaplint-object-naming-compile", Key: Key{"src/rules/object_naming.ts", "ObjectNaming.compile", "KindMethodDeclaration"}, SHA256: "f45155650ad0008e85182cc0327a4e801a253289bf04ca7851ea48c7ab1e7695",
			Rationale: "the lowered configuration is an ObjectNamingConf, whose string-valued keys other than patternKind and severity are its object type fields; each present one is compiled with flag i, and patterns is only read with get",
			Patterns: &Patterns{Statements: map[string]func() *hir.Stmt{
				"for (const [key, value] of Object.entries(config)) {\n      if (typeof value === \"string\" && key !== \"patternKind\" && key !== \"severity\") {\n        patterns.set(key, new RegExp(value, \"i\"));\n      }\n    }": func() *hir.Stmt {
					config := hir.V("config", hir.Ref("src/rules/object_naming.ts.ObjectNamingConf"))
					patterns := hir.V("patterns", hir.T(hir.OrderedMap, str, hir.T(hir.RegExp)))
					body := []*hir.Stmt{}
					for _, f := range fields {
						value := &hir.Expr{Kind: hir.FieldGet, Name: f, Type: ostr, X: config}
						regex := &hir.Expr{Kind: hir.New, Type: hir.T(hir.RegExp), Args: []*hir.Expr{{Kind: hir.Narrow, Type: str, X: value}, hir.L(str, "i")}}
						body = append(body, &hir.Stmt{Kind: hir.If, X: &hir.Expr{Kind: hir.Unary, Op: "!", Type: b, X: &hir.Expr{Kind: hir.IsUndefined, Type: b, X: value}}, Body: hir.B(
							&hir.Stmt{Kind: hir.ExprStmt, X: rtOp("map.set", patterns.Type, patterns, hir.L(str, f), regex)},
						)})
					}
					return hir.B(body...)
				},
			}}},
	}
}

// registryParenExpressions types PAREN_EXPRESSIONS by class value.
//
// The set holds Expressions namespace classes typed `unknown`, and is only
// asked has(type.constructor): a ClassValue set compares the same class
// identities.
func registryParenExpressions() []Entry {
	return []Entry{
		{ID: "abaplint-paren-expressions-classes", Key: Key{"src/rules/parser_missing_space.ts", "PAREN_EXPRESSIONS", "KindVariableDeclaration"}, SHA256: "e03edd4732ffbdd7a5a560c31738654dcc14a2abb29cb358c7ffadb8dcd70e4b",
			Rationale: "every element is an Expressions namespace class and the only query is has(type.constructor); a ClassValue set compares the same class identities",
			Patterns:  &Patterns{Annotations: map[string]hir.Type{"unknown": hir.T(hir.ClassValue)}}},
	}
}

// registrySelectFunctionType traps where handleInto would pass a closure.
//
// The pruned build has no function values. The statement follows
// `const sourceInfos = this.buildDatabaseSourceInfos(...)`, which, like
// inferFunctionType and findFieldType, only the upstream workload executes:
// its body is a coverage trap, so this statement is unreachable and a
// located trap keeps that refusal explicit.
func registrySelectFunctionType() []Entry {
	return []Entry{
		{ID: "abaplint-select-function-type-trap", Key: Key{"src/abap/5_syntax/expressions/select.ts", "Select.handleInto", "KindMethodDeclaration"}, SHA256: "a72bdc4c995f4fbc6e10cf49cbf09dc45f4e202bbbcbed6288fd2a7020f58206",
			Rationale: "the preceding buildDatabaseSourceInfos call, like inferFunctionType and findFieldType, is executed only by the upstream workload and traps in this build, so the closure argument is unreachable; a located trap replaces it",
			Patterns: &Patterns{Statements: map[string]func() *hir.Stmt{
				"type = this.inferFunctionType(fn, code => this.findFieldType(code, sourceInfos, input.scope)) || type;": func() *hir.Stmt {
					return &hir.Stmt{Kind: hir.Trap, Name: "src/abap/5_syntax/expressions/select.ts:429"}
				},
			}}},
	}
}
