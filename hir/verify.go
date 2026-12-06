package hir

import (
	"fmt"
	"math"
	"reflect"
)

type Error struct {
	Node
	Message string
}

func (e Error) Error() string { return fmt.Sprintf("node %d (%s): %s", e.ID, e.Source, e.Message) }

type verifier struct {
	p          *Program
	errors     []error
	classes    map[string]*Class
	interfaces map[string]*Interface
}

// VerifyBody checks one body against all declarations in p. This is also used
// by opt-in partial lowering to attribute failures without relying on node IDs
// (synthetic operands may have ID zero).
func VerifyBody(p *Program, c *Class, m *Method) []error {
	v := &verifier{p: p, classes: map[string]*Class{}, interfaces: map[string]*Interface{}}
	for _, x := range p.Classes {
		v.classes[x.Name] = x
	}
	for _, x := range p.Interfaces {
		v.interfaces[x.Name] = x
	}
	v.body(c, m)
	return v.errors
}

func Verify(p *Program) []error {
	v := &verifier{p: p, classes: map[string]*Class{}, interfaces: map[string]*Interface{}}
	if p == nil {
		v.fail(Node{}, "nil program")
		return v.errors
	}
	for _, c := range p.Classes {
		if c == nil {
			v.fail(Node{}, "nil class")
			continue
		}
		if _, ok := v.classes[c.Name]; ok || c.Name == "" {
			v.fail(c.Node, "duplicate or empty class "+c.Name)
		}
		v.classes[c.Name] = c
	}
	for _, i := range p.Interfaces {
		if i == nil {
			v.fail(Node{}, "nil interface")
			continue
		}
		if _, ok := v.interfaces[i.Name]; ok || i.Name == "" || v.classes[i.Name] != nil {
			v.fail(i.Node, "duplicate or empty interface "+i.Name)
		}
		v.interfaces[i.Name] = i
	}
	for _, c := range p.Classes {
		if c == nil {
			continue
		}
		seen := map[string]bool{}
		for n := c.Name; n != ""; {
			if seen[n] {
				v.fail(c.Node, "inheritance cycle")
				break
			}
			seen[n] = true
			b := v.classes[n]
			if b == nil {
				v.fail(c.Node, "unresolved base "+n)
				break
			}
			n = b.Super
		}
	}
	if len(v.errors) > 0 {
		return v.errors
	}
	// Reject nil declarations before any signature or member lookup uses them.
	for _, i := range p.Interfaces {
		for _, m := range i.Methods {
			if m == nil {
				v.fail(i.Node, "nil interface method")
			}
		}
	}
	for _, c := range p.Classes {
		for _, m := range c.Methods {
			if m == nil {
				v.fail(c.Node, "nil class method")
			}
		}
	}
	if len(v.errors) > 0 {
		return v.errors
	}
	for _, i := range p.Interfaces {
		names := map[string]bool{}
		for _, m := range i.Methods {
			v.signature(m)
			if names[m.Name] || m.Name == "" || m.Static {
				v.fail(m.Node, "duplicate or static interface method")
			}
			names[m.Name] = true
		}
	}
	for _, c := range p.Classes {
		names := map[string]bool{}
		for _, f := range c.Fields {
			v.typ(f.Node, f.Type)
			if names[f.Name] || f.Name == "" || v.field(c.Super, f.Name) != nil || v.method(c.Super, f.Name) != nil {
				v.fail(f.Node, "duplicate or empty member")
			}
			names[f.Name] = true
		}
		for _, m := range c.Methods {
			v.signature(m)
			if m.Name == classConstructor {
				// The implicit static class constructor: no parameters, no result,
				// never virtual or abstract, exactly one per class, and it may not
				// be called explicitly.
				if !m.Static || m.Virtual || m.Abstract || len(m.Params) != 0 || m.Result.Kind != Void {
					v.fail(m.Node, "invalid class constructor")
				}
				if names[m.Name] {
					v.fail(m.Node, "duplicate class constructor")
				}
			}
			if names[m.Name] || m.Name == "" || v.field(c.Super, m.Name) != nil {
				v.fail(m.Node, "duplicate member "+m.Name)
			}
			names[m.Name] = true
			if m.Abstract && (!c.Abstract || !m.Virtual || m.Static) {
				v.fail(m.Node, "invalid abstract method")
			}
			if base := v.method(c.Super, m.Name); base != nil && m.Name != classConstructor {
				if !base.Virtual || m.Static || !sameSignature(base, m) {
					v.fail(m.Node, "invalid override "+m.Name)
				}
			}
			v.body(c, m)
		}
		if c.Ctor != nil {
			v.signature(c.Ctor)
			if c.Ctor.Static || c.Ctor.Abstract || c.Ctor.Result.Kind != Void {
				v.fail(c.Ctor.Node, "invalid constructor")
			}
			v.body(c, c.Ctor)
		}
		if !c.Abstract {
			for b := c; b != nil; b = v.classes[b.Super] {
				for _, m := range b.Methods {
					if m.Abstract {
						impl := v.method(c.Name, m.Name)
						if impl == nil || impl.Abstract {
							v.fail(c.Node, "missing abstract implementation "+m.Name)
						}
					}
				}
			}
		}
		for _, name := range c.Implements {
			i := v.interfaces[name]
			if i == nil {
				v.fail(c.Node, "unresolved interface "+name)
				continue
			}
			for _, m := range i.Methods {
				impl := v.method(c.Name, m.Name)
				if impl == nil || impl.Static || !sameSignature(m, impl) || (!c.Abstract && impl.Abstract) {
					v.fail(c.Node, "missing interface implementation "+m.Name)
				}
			}
		}
	}
	return v.errors
}
func (v *verifier) fail(n Node, s string) { v.errors = append(v.errors, Error{n, s}) }

// classConstructor names the implicit static class constructor method. It is
// emitted as ABAP's CLASS-METHODS class_constructor and runs implicitly.
const classConstructor = "class_constructor"

// RootObject names the TypeScript `object` root: a ClassRef to it accepts
// every reference value and is emitted as ABAP's REF TO object.
var RootObject = "builtin.object"

func (v *verifier) typ(n Node, t Type) {
	arity := 0
	switch t.Kind {
	case Bool, Number, I32, I64, String, Void:
	case ClassRef:
		if t.Name != RootObject && v.classes[t.Name] == nil {
			v.fail(n, "unresolved class "+t.Name)
		}
	case ClassValue, RegExp, Dynamic:
		// Value types without arguments: class descriptors, compiled regexes,
		// tagged union boxes.
	case InterfaceRef:
		if v.interfaces[t.Name] == nil {
			v.fail(n, "unresolved interface "+t.Name)
		}
	case Optional, Array, OrderedSet, Promise:
		arity = 1
	case OrderedMap:
		arity = 2
	default:
		v.fail(n, "unknown type "+t.String())
	}
	if len(t.Args) != arity {
		v.fail(n, "invalid type arguments "+t.String())
		return
	}
	for _, a := range t.Args {
		v.typ(n, a)
		if a.Kind == Void && t.Kind != Promise {
			v.fail(n, "void type argument")
		}
	}
	if t.Kind == Optional && t.Args[0].Kind == Optional {
		v.fail(n, "nested optional")
	}
	if t.Kind == OrderedMap || t.Kind == OrderedSet {
		k := t.Args[0]
		if k.Kind != Number && k.Kind != String && k.Kind != I32 && k.Kind != I64 && k.Kind != ClassRef && k.Kind != InterfaceRef && k.Kind != ClassValue {
			v.fail(n, "unsupported collection key "+k.String())
		}
	}
}
func (v *verifier) signature(m *Method) {
	v.typ(m.Node, m.Result)
	seen := map[string]bool{}
	for _, p := range m.Params {
		v.typ(m.Node, p.Type)
		if seen[p.Name] || p.Name == "" || p.Type.Kind == Void {
			v.fail(m.Node, "invalid parameter "+p.Name)
		}
		seen[p.Name] = true
	}
	if m.Static && m.Virtual {
		v.fail(m.Node, "static virtual method")
	}
}
func sameSignature(a, b *Method) bool {
	if !a.Result.Equal(b.Result) || len(a.Params) != len(b.Params) {
		return false
	}
	for i, p := range a.Params {
		if p.Name != b.Params[i].Name || !p.Type.Equal(b.Params[i].Type) {
			return false
		}
	}
	return true
}
func (v *verifier) method(owner, name string) *Method {
	if i := v.interfaces[owner]; i != nil {
		for _, m := range i.Methods {
			if m.Name == name {
				return m
			}
		}
		return nil
	}
	for c := v.classes[owner]; c != nil; c = v.classes[c.Super] {
		for _, m := range c.Methods {
			if m.Name == name {
				return m
			}
		}
	}
	return nil
}
func (v *verifier) field(owner, name string) *Field {
	for c := v.classes[owner]; c != nil; c = v.classes[c.Super] {
		for i := range c.Fields {
			if c.Fields[i].Name == name {
				return &c.Fields[i]
			}
		}
	}
	return nil
}
func (v *verifier) accepts(dst, src Type) bool {
	if dst.Equal(src) {
		return true
	}
	if dst.Kind == Optional && len(dst.Args) == 1 {
		if src.Kind == Optional {
			return v.accepts(dst.Args[0], src.Args[0])
		}
		return v.accepts(dst.Args[0], src)
	}
	// The TS `object` root accepts every reference value.
	if dst.Kind == ClassRef && dst.Name == RootObject && (src.IsRef() || src.Kind == Optional) {
		return true
	}
	// Arrays are covariant like TypeScript's: the aliasing (mutating through
	// the wider view) is JavaScript's semantics and is preserved by not
	// copying.
	if dst.Kind == Array && src.Kind == Array && len(dst.Args) == 1 && len(src.Args) == 1 {
		return v.accepts(dst.Args[0], src.Args[0])
	}
	if dst.Kind == InterfaceRef && src.Kind == InterfaceRef {
		d, s := v.interfaces[dst.Name], v.interfaces[src.Name]
		if d == nil || s == nil {
			return false
		}
		for _, m := range d.Methods {
			other := v.method(src.Name, m.Name)
			if other == nil || !sameSignature(m, other) {
				return false
			}
		}
		return true
	}
	if src.Kind == ClassRef {
		for c := v.classes[src.Name]; c != nil; c = v.classes[c.Super] {
			if dst.Kind == ClassRef && c.Name == dst.Name {
				return true
			}
			for _, i := range c.Implements {
				if dst.Kind == InterfaceRef && dst.Name == i {
					return true
				}
			}
		}
	}
	return false
}

// crossCastable reports whether a checked cast between a class and an
// interface can succeed: some lowered class is a subtype of both (the
// emitter routes such casts through the object root and `?=` raises when
// the run-time object is neither).
func (v *verifier) crossCastable(base, target Type) bool {
	if base.Kind == target.Kind || !(base.Kind == ClassRef || base.Kind == InterfaceRef) || !(target.Kind == ClassRef || target.Kind == InterfaceRef) {
		return false
	}
	for _, c := range v.classes {
		ref := Ref(c.Name)
		if v.accepts(base, ref) && v.accepts(target, ref) {
			return true
		}
	}
	return false
}

func (v *verifier) body(c *Class, m *Method) {
	if m.Abstract {
		if m.Body != nil {
			v.fail(m.Node, "abstract method has body")
		}
		return
	}
	if m.Body == nil {
		v.fail(m.Node, "missing method body")
		return
	}
	env := map[string]Type{}
	for _, p := range m.Params {
		env[p.Name] = p.Type
	}
	v.stmt(c, m, m.Body, env, 0)
	if m.Result.Kind != Void && !returns(m.Body) {
		v.fail(m.Node, "method may fall through without return")
	}
}

// exits reports a return, break or continue anywhere in the block.
func exits(s *Stmt) bool {
	if s == nil {
		return false
	}
	switch s.Kind {
	case Return, Break, Continue:
		return true
	}
	for _, x := range s.List {
		if exits(x) {
			return true
		}
	}
	return exits(s.Body) || exits(s.Else)
}

// CanFallThrough reports whether the verifier lacks a proof that every path
// terminates. Frontends use the same proof when preserving implicit returns.
func CanFallThrough(s *Stmt) bool { return !returns(s) }

func returns(s *Stmt) bool {
	if s == nil {
		return false
	}
	switch s.Kind {
	case Async:
		return returns(s.Body)
	case Return, Throw, Trap:
		return true
	case Block:
		for _, x := range s.List {
			if returns(x) {
				return true
			}
		}
	case If, Try:
		return returns(s.Body) && returns(s.Else)
	case While:
		return s.X != nil && s.X.Kind == Lit && s.X.Value == true && !exitsLoop(s.Body)
	}
	return false
}

// A literal infinite loop cannot fall through unless its body can break it.
func exitsLoop(s *Stmt) bool {
	if s == nil {
		return false
	}
	if s.Kind == Break {
		return true
	}
	if s.Kind == While || s.Kind == ForEach {
		return false
	}
	for _, child := range s.List {
		if exitsLoop(child) {
			return true
		}
	}
	return exitsLoop(s.Body) || exitsLoop(s.Else)
}
func clone(env map[string]Type) map[string]Type {
	r := map[string]Type{}
	for k, t := range env {
		r[k] = t
	}
	return r
}
func (v *verifier) stmt(c *Class, m *Method, s *Stmt, env map[string]Type, loops int) {
	if s == nil {
		return
	}
	check := func(e *Expr) Type { return v.expr(c, m, e, env) }
	assign := func(t Type, e *Expr) {
		if got := check(e); !v.accepts(t, got) {
			v.fail(s.Node, "assignment type mismatch: "+t.String()+" <- "+got.String())
		}
	}
	switch s.Kind {
	case Block:
		scope := clone(env)
		declared := map[string]bool{}
		for _, x := range s.List {
			if x != nil && x.Kind == VarDecl {
				// A nested block may shadow an enclosing local (the emitter
				// allocates a fresh temporary per declaration); redeclaring
				// a name within the same block is an error.
				if declared[x.Name] {
					v.fail(x.Node, "invalid local "+x.Name)
				}
				declared[x.Name] = true
				delete(scope, x.Name)
			}
			v.stmt(c, m, x, scope, loops)
		}
	case VarDecl:
		v.typ(s.Node, s.Type)
		if _, ok := env[s.Name]; ok || s.Name == "" || s.Type.Kind == Void {
			v.fail(s.Node, "invalid local "+s.Name)
		}
		if s.X != nil {
			assign(s.Type, s.X)
		}
		env[s.Name] = s.Type
	case Assign:
		t := check(s.X)
		if s.X == nil || (s.X.Kind != Local && s.X.Kind != FieldGet && s.X.Kind != StaticGet && s.X.Kind != IndexGet) {
			v.fail(s.Node, "invalid assignment target")
		}
		assign(t, s.Y)
	case ExprStmt:
		check(s.X)
	case If, While:
		if check(s.X).Kind != Bool {
			v.fail(s.Node, "condition must be bool")
		}
		n := loops
		if s.Kind == While {
			n++
		}
		v.stmt(c, m, s.Body, clone(env), n)
		v.stmt(c, m, s.Else, clone(env), loops)
	case ForEach:
		t := check(s.X)
		if t.Kind != Array || len(t.Args) != 1 || !s.Type.Equal(t.Args[0]) {
			v.fail(s.Node, "foreach requires matching array")
		}
		e := clone(env)
		e[s.Name] = s.Type
		v.stmt(c, m, s.Body, e, loops+1)
	case Break, Continue:
		if loops == 0 {
			v.fail(s.Node, "loop control outside loop")
		}
	case Return:
		if s.X == nil {
			if m.Result.Kind != Void {
				v.fail(s.Node, "missing return value")
			}
		} else {
			assign(m.Result, s.X)
		}
	case Trap:
		if s.Name == "" {
			v.fail(s.Node, "trap without source location")
		}
	case Throw:
		if check(s.X).Kind == Void {
			v.fail(s.Node, "void throw")
		}
	case Async:
		if s != m.Body || s.Body == nil {
			v.fail(s.Node, "async boundary must be the method body")
		}
		if m.Result.Kind != Promise {
			v.fail(s.Node, "async requires a settled promise result")
		}
		v.stmt(c, m, s.Body, clone(env), loops)
	case Try:
		v.typ(s.Node, s.Type)
		v.stmt(c, m, s.Body, clone(env), loops)
		e := clone(env)
		e[s.Name] = s.Type
		v.stmt(c, m, s.Else, e, loops)
	case Finally:
		if s.Body == nil || s.Else == nil {
			v.fail(s.Node, "finally needs a body and a finally block")
			break
		}
		if exits(s.Body) {
			v.fail(s.Node, "finally body must not return, break or continue")
		}
		// Both blocks run at loop depth 0 of their own: a break inside the
		// finally block would not be a loop control of the enclosing loop.
		v.stmt(c, m, s.Body, clone(env), 0)
		v.stmt(c, m, s.Else, clone(env), 0)
	default:
		v.fail(s.Node, "unknown statement "+string(s.Kind))
	}
}
func (v *verifier) expr(c *Class, m *Method, e *Expr, env map[string]Type) Type {
	if e == nil {
		v.fail(m.Node, "missing expression")
		return T(Void)
	}
	if e.CheckIntegerOverflow && !(e.Type.Kind == I64 && (e.Kind == Binary && (e.Op == "+" || e.Op == "-" || e.Op == "*") || e.Kind == Unary && e.Op == "-")) {
		v.fail(e.Node, "invalid checked integer arithmetic")
	}
	v.typ(e.Node, e.Type)
	t := e.Type
	check := func(x *Expr) Type { return v.expr(c, m, x, env) }
	eq := func(a, b Type) {
		if !a.Equal(b) {
			v.fail(e.Node, "expression type mismatch: "+a.String()+" / "+b.String())
		}
	}
	args := func(params []Type) {
		if len(params) != len(e.Args) {
			v.fail(e.Node, "call arity mismatch")
		}
		for i, x := range e.Args {
			a := check(x)
			if i < len(params) && !v.accepts(params[i], a) {
				v.fail(e.Node, "call argument type mismatch: "+params[i].String()+" <- "+a.String()+" in "+string(e.Kind)+" "+e.Owner+"."+e.Name)
			}
		}
	}
	switch e.Kind {
	case Lit:
		lt := t
		if t.Kind == Optional && len(t.Args) == 1 {
			lt = t.Args[0]
		}
		valid := false
		if e.Value == nil {
			valid = t.Kind == Optional
		} else {
			switch lt.Kind {
			case Bool:
				_, valid = e.Value.(bool)
			case String:
				_, valid = e.Value.(string)
			case Number, I32, I64:
				r := reflect.ValueOf(e.Value)
				valid = r.Kind() >= reflect.Int && r.Kind() <= reflect.Float64
				if valid {
					var f float64
					if r.Kind() <= reflect.Int64 {
						f = float64(r.Int())
					} else if r.Kind() <= reflect.Uintptr {
						f = float64(r.Uint())
					} else {
						f = r.Float()
					}
					if lt.Kind != Number {
						valid = f == math.Trunc(f) && !math.IsInf(f, 0) && !math.IsNaN(f)
						if lt.Kind == I32 {
							valid = valid && f >= -2147483648 && f <= 2147483647
						} else if r.Kind() >= reflect.Uint && r.Kind() <= reflect.Uintptr {
							valid = valid && r.Uint() <= math.MaxInt64
						} else if r.Kind() == reflect.Float32 || r.Kind() == reflect.Float64 {
							valid = valid && f >= -9223372036854775808.0 && f < 9223372036854775808.0
						}
					}
				}
			}
		}
		if !valid {
			v.fail(e.Node, "invalid literal")
		}
	case Local:
		a, ok := env[e.Name]
		if !ok {
			v.fail(e.Node, "unresolved local "+e.Name)
		} else {
			eq(t, a)
		}
	case This:
		if m.Static {
			v.fail(e.Node, "this in static method")
		}
		eq(t, Ref(c.Name))
	case FieldGet, StaticGet:
		owner := e.Owner
		if e.Kind == FieldGet {
			a := check(e.X)
			owner = a.Name
			if a.Kind != ClassRef {
				v.fail(e.Node, "field on non-class")
			}
		}
		f := v.field(owner, e.Name)
		if f == nil {
			v.fail(e.Node, "unresolved field "+e.Name)
		} else {
			eq(t, f.Type)
			if f.Static != (e.Kind == StaticGet) {
				v.fail(e.Node, "field static mismatch")
			}
		}
	case IndexGet:
		a := check(e.X)
		eq(check(e.Y), T(I32))
		if a.Kind != Array || len(a.Args) != 1 {
			v.fail(e.Node, "index on non-array")
		} else {
			eq(t, a.Args[0])
		}
	case DirectCall, VirtualCall, SuperCall:
		if e.Kind == VirtualCall && e.X == nil {
			v.fail(e.Node, "virtual call requires object receiver")
		}
		owner := e.Owner
		if e.Kind == SuperCall {
			owner = c.Super
			if m.Static {
				v.fail(e.Node, "super in static method")
			}
		} else if e.X != nil {
			a := check(e.X)
			owner = a.Name
			if a.Kind != ClassRef && a.Kind != InterfaceRef {
				v.fail(e.Node, "call on non-object")
			}
		}
		f := v.method(owner, e.Name)
		if e.Kind == SuperCall && e.Name == "constructor" {
			f = v.p.Constructor(owner)
			if m != c.Ctor {
				v.fail(e.Node, "constructor call outside constructor")
			}
		}
		if f != nil && f.Name == classConstructor && e.Kind != SuperCall {
			v.fail(e.Node, "class constructor is implicit")
			f = nil
		}
		if f == nil {
			v.fail(e.Node, "unresolved method "+e.Name)
		} else {
			eq(t, f.Result)
			ps := []Type{}
			for _, p := range f.Params {
				ps = append(ps, p.Type)
			}
			args(ps)
			if e.Kind == SuperCall && (f.Static || f.Abstract) {
				v.fail(e.Node, "invalid super call")
			}
			if e.Kind == VirtualCall && !f.Virtual && v.interfaces[owner] == nil {
				v.fail(e.Node, "virtual call on non-virtual method")
			}
			if e.Kind == DirectCall && ((e.X == nil) != f.Static || f.Virtual) {
				v.fail(e.Node, "invalid direct call")
			}
		}
	case New:
		if t.Kind == ClassRef {
			cl := v.classes[t.Name]
			if cl != nil {
				if cl.Abstract {
					v.fail(e.Node, "new abstract class")
				}
				ps := []Type{}
				if ctor := v.p.Constructor(cl.Name); ctor != nil {
					for _, p := range ctor.Params {
						ps = append(ps, p.Type)
					}
				}
				args(ps)
			}
		} else if t.Kind == Array {
			// Either a fresh empty array or new Array<T>(n) with n initial
			// (still-undefined) slots.
			if len(e.Args) == 1 {
				if check(e.Args[0]).Kind != I32 {
					v.fail(e.Node, "array size must be i32")
				}
			} else {
				args(nil)
			}
		} else if t.Kind == OrderedMap || t.Kind == OrderedSet {
			args(nil)
		} else if t.Kind == RegExp {
			// new RegExp(pattern[, flags]): the flags may be omitted.
			if len(e.Args) == 1 {
				eq(check(e.Args[0]), T(String))
			} else {
				args([]Type{T(String), T(String)})
			}
		} else {
			v.fail(e.Node, "unsupported allocation")
		}
	case Binary:
		a, b := check(e.X), check(e.Y)
		eq(a, b)
		switch e.Op {
		case "==", "!=":
			eq(t, T(Bool))
			if a.Kind == Void || b.Kind == Void {
				v.fail(e.Node, "void equality operand")
			}
		case "<", "<=", ">", ">=":
			eq(t, T(Bool))
			if !numeric(a) {
				v.fail(e.Node, "non-numeric comparison")
			}
		case "&&", "||":
			eq(a, T(Bool))
			eq(t, T(Bool))
		case "+", "-", "*", "/", "%":
			eq(t, a)
			if !numeric(a) {
				v.fail(e.Node, "non-numeric arithmetic")
			}
		default:
			v.fail(e.Node, "unknown binary operator")
		}
	case Unary:
		a := check(e.X)
		eq(a, t)
		if e.Op == "!" {
			eq(t, T(Bool))
		} else if e.Op != "-" || !numeric(t) {
			v.fail(e.Node, "invalid unary operator")
		}
	case Conditional:
		if t.Kind == Void {
			v.fail(e.Node, "void conditional")
		}
		eq(check(e.X), T(Bool))
		if !v.accepts(t, check(e.Y)) || !v.accepts(t, check(e.Z)) {
			v.fail(e.Node, "conditional type mismatch")
		}
	case InstanceOf:
		a := check(e.X)
		eq(t, T(Bool))
		if e.Y != nil {
			// A dynamic class-value operand: the descriptor chain is walked
			// at run time.
			if a.Kind != ClassRef && a.Kind != InterfaceRef && a.Kind != Optional && a.Kind != Dynamic {
				v.fail(e.Node, "instanceof on non-object")
			}
			if check(e.Y).Kind != ClassValue {
				v.fail(e.Node, "instanceof needs a class value operand")
			}
			break
		}
		if (a.Kind != ClassRef && a.Kind != InterfaceRef && a.Kind != Optional) || (v.classes[e.Owner] == nil && v.interfaces[e.Owner] == nil) {
			v.fail(e.Node, "invalid instanceof")
		}
	case IsUndefined:
		a := check(e.X)
		eq(t, T(Bool))
		if a.Kind != Optional && !a.IsRef() {
			v.fail(e.Node, "undefined test needs optional or reference")
		}
	case ToBoolean:
		a := check(e.X)
		eq(t, T(Bool))
		if a.Kind == Void || a.Kind == ClassValue {
			v.fail(e.Node, "invalid boolean conversion")
		}
	case Narrow:
		// A checker-proven typed view: unwrapping an Optional or downcasting a
		// reference to a proven subtype. The emitter never invents the proof; a
		// failed runtime cast raises instead of returning a wrong reference.
		a := check(e.X)
		base := a
		if base.Kind == Optional {
			base = base.Args[0]
		}
		target := t
		if target.Kind == Optional {
			target = target.Args[0]
		}
		if !(a.Kind == Optional && base.Equal(target)) && ((target.Kind != ClassRef && target.Kind != InterfaceRef && target.Kind != Array) || (!v.accepts(base, target) && !v.accepts(target, base) && !v.crossCastable(base, target))) {
			v.fail(e.Node, "invalid narrowing "+a.String()+" to "+t.String())
		}
	case ClassOf, FreshClassOf:
		if e.Kind == FreshClassOf && (v.classes[e.Owner] == nil || !v.classes[e.Owner].Scoped) {
			v.fail(e.Node, "freshclassof requires a scoped class")
		}
		if v.classes[e.Owner] == nil {
			v.fail(e.Node, "classof unresolved class "+e.Owner)
		} else if e.Kind == ClassOf && v.classes[e.Owner].Scoped {
			v.fail(e.Node, "scoped class requires a lexical descriptor binding")
		}
		eq(t, T(ClassValue))
	case NumericMinMax:
		a := check(e.X)
		if e.Y == nil {
			if a.Kind != Array || len(a.Args) != 1 {
				v.fail(e.Node, "numeric min/max requires a numeric array")
			} else {
				eq(a.Args[0], t)
			}
		} else {
			eq(a, check(e.Y))
			eq(a, t)
		}
		if !numeric(t) || (e.Op != "min" && e.Op != "max") {
			v.fail(e.Node, "invalid numeric min/max")
		}
	case CheckedNumericConvert:
		a := check(e.X)
		r := e.Range
		if !numeric(a) || (t.Kind != I32 && t.Kind != I64) || r == nil || r.Min > r.Max || r.Min < -9007199254740991 || r.Max > 9007199254740991 || t.Kind == I32 && (r.Min < math.MinInt32 || r.Max > math.MaxInt32) {
			v.fail(e.Node, "invalid checked integer conversion")
		}
	case NumericConvert:
		a := check(e.X)
		if !numeric(a) || !numeric(t) {
			v.fail(e.Node, "numeric conversion requires numeric types")
		}
		if !(t.Kind == Number || a.Kind == I32 && t.Kind == I64) {
			r := e.Range
			if r == nil || r.Min > r.Max || r.Min < -9007199254740991 || r.Max > 9007199254740991 || t.Kind == I32 && (r.Min < math.MinInt32 || r.Max > math.MaxInt32) {
				v.fail(e.Node, "numeric narrowing requires an integer range proof")
			}
		}
	case Cast:
		// An unchecked view (TypeScript `as`): the front end records no proof;
		// a wrong view raises at run time instead of aliasing the wrong type.
		a := check(e.X)
		if (t.Kind != ClassRef && t.Kind != InterfaceRef) || !(a.IsRef() || (a.Kind == Optional && a.Args[0].IsRef())) {
			v.fail(e.Node, "invalid cast "+a.String()+" to "+t.String())
		}
	case Seq:
		if e.Stmt == nil || e.Stmt.Kind != Block {
			v.fail(e.Node, "seq requires a block")
		}
		scope := clone(env)
		if e.Stmt != nil && e.Stmt.Kind == Block {
			for _, stmt := range e.Stmt.List {
				v.stmt(c, m, stmt, scope, 0)
			}
		}
		eq(t, v.expr(c, m, e.Y, scope))
	case PromiseFulfill:
		if t.Kind != Promise || len(t.Args) != 1 {
			v.fail(e.Node, "fulfillment requires a settled promise")
			break
		}
		if e.X == nil {
			if t.Args[0].Kind != Void {
				v.fail(e.Node, "missing fulfillment value")
			}
		} else {
			eq(t.Args[0], check(e.X))
		}
	case PromiseReject:
		if t.Kind != Promise {
			v.fail(e.Node, "rejection requires a settled promise")
		}
		if check(e.X).Kind == Void {
			v.fail(e.Node, "void rejection payload")
		}
	case PromiseAwait:
		a := check(e.X)
		// Optional draining is restricted to the front end's certified progress
		// calls. Absence has the same undefined result as Promise<void>.
		if a.Kind == Optional && len(a.Args) == 1 && a.Args[0].Equal(T(Promise, T(Void))) {
			a = a.Args[0]
		}
		if a.Kind != Promise || len(a.Args) != 1 {
			v.fail(e.Node, "await requires a certified settled promise")
		} else {
			eq(t, a.Args[0])
		}
	case RuntimeOp:
		a := check(e.X)
		if SpecialOps[e.Op] {
			v.specialOp(e, a, check, args, eq, t)
			break
		}
		ps, r, ok := RuntimeSignature(e.Op, a)
		if !ok {
			v.fail(e.Node, "unsupported runtime op "+e.Op+" on "+a.String())
		} else {
			eq(t, r)
			args(ps)
		}
	default:
		v.fail(e.Node, "unknown expression "+string(e.Kind))
	}
	return t
}
func numeric(t Type) bool { return t.Kind == Number || t.Kind == I32 || t.Kind == I64 }

// specialOp verifies the ops whose typing rules depend on more than the
// receiver kind: boxed dynamic values, class values and their factories.
func (v *verifier) specialOp(e *Expr, a Type, check func(*Expr) Type, args func([]Type), eq func(a, b Type), t Type) {
	ref := func(x Type) bool { return x.Kind == ClassRef || x.Kind == InterfaceRef }
	switch e.Op {
	case "chai.throwMatch":
		if a.Kind != Dynamic && !(a.Kind == InterfaceRef && a.Name == "closure.thunk") {
			v.fail(e.Node, "chai throw needs a thunk or boxed callable")
		}
		eq(t, T(Bool))
		args([]Type{T(String)})
	case "json.stringifySubset":
		if a.Kind == Void {
			v.fail(e.Node, "JSON writer needs a value")
		}
		eq(t, T(String))
		args(nil)
	case "json.stringifyConfig":
		if a.Kind != ClassRef || a.Name != "src/_config.ts.IConfig" {
			v.fail(e.Node, "json.stringifyConfig needs the pinned IConfig data class reference")
		}
		eq(t, T(String))
		args([]Type{T(Optional, T(Dynamic)), T(Optional, T(String))})
	case "object.get", "object.hasOwn", "object.has":
		if a.Kind != ClassRef {
			v.fail(e.Node, "property lookup needs a class receiver")
		}
		args([]Type{T(String)})
		if e.Op == "object.get" {
			eq(t, T(Dynamic))
		} else {
			eq(t, T(Bool))
		}
	case "object.checkedClassView":
		if a.Kind != ClassRef || t.Kind != ClassRef || !(v.accepts(a, t) || v.accepts(t, a) || v.sharedClassBase(a.Name, t.Name)) {
			v.fail(e.Node, "checked class view needs related nominal class references")
		}
		args(nil)
	case "object.classOf":
		if !ref(a) && !(a.Kind == Optional && ref(a.Args[0])) {
			v.fail(e.Node, "classof needs an object receiver")
		}
		eq(t, T(ClassValue))
	case "classvalue.new", "classvalue.newArgs":
		if a.Kind != ClassValue {
			v.fail(e.Node, "classvalue.new needs a class value")
		}
		if !ref(t) {
			v.fail(e.Node, "classvalue.new needs a reference result")
		}
		if e.Op == "classvalue.newArgs" {
			args([]Type{T(Array, T(Dynamic))})
		} else {
			args(nil)
		}
	case "dynamic.of", "chai.box":
		if a.Kind == Void {
			v.fail(e.Node, "void box")
		}
		eq(t, T(Dynamic))
		args(nil)
	case "dynamic.materialize":
		if a.Kind != Dynamic || t.Kind != ClassRef {
			v.fail(e.Node, "dynamic.materialize needs Dynamic in and a data class reference out")
		}
		args(nil)
	case "dynamic.classView":
		if a.Kind != Dynamic || t.Kind != ClassRef || t.Name == RootObject {
			v.fail(e.Node, "dynamic.classView needs Dynamic in and a named class reference out")
		}
		args(nil)
	case "dynamic.arrayView":
		if a.Kind != Dynamic || t.Kind != Array || len(t.Args) != 1 || (t.Args[0].Kind != String && t.Args[0].Kind != ClassRef) {
			v.fail(e.Node, "dynamic.arrayView needs Dynamic in and a string or class-reference array out")
		}
		args(nil)
	case "dynamic.asRef":
		if a.Kind != Dynamic || !(ref(t) || t.Kind == Array || t.Kind == OrderedMap || t.Kind == OrderedSet) {
			v.fail(e.Node, "dynamic.asRef needs Dynamic in and a reference out")
		}
		args(nil)
	case "regexp.new":
		eq(t, T(RegExp))
		if len(e.Args) == 1 {
			eq(check(e.Args[0]), T(String))
		} else {
			args([]Type{T(String), T(String)})
		}
	default:
		v.fail(e.Node, "unknown special op "+e.Op)
	}
}

// Sibling static views may carry a different runtime class; the backend still
// checks the actual nominal target before publishing the reference.
func (v *verifier) sharedClassBase(a, b string) bool {
	for x := v.classes[a]; x != nil; x = v.classes[x.Super] {
		for y := v.classes[b]; y != nil; y = v.classes[y.Super] {
			if x.Name == y.Name {
				return true
			}
		}
	}
	return false
}
