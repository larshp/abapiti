package golang

import (
	"strconv"
	"strings"

	"github.com/oisee/abapiti/hir"
)

func (e *emitter) descriptor(c *hir.Class) {
	parent := "nil"
	if c.Super != "" {
		parent = "&" + e.name("descriptor."+c.Super)
	}
	tsName := c.Name
	if i := strings.LastIndex(tsName, "."); i >= 0 {
		tsName = tsName[i+1:]
	}
	var names []string
	for _, f := range c.Fields {
		if f.Static {
			names = append(names, "str("+strconv.Quote(f.Name)+")")
		}
	}
	for _, m := range c.Methods {
		if m.Static && m.Name != "class_constructor" {
			names = append(names, "str("+strconv.Quote(m.Name)+")")
		}
	}
	ctor, _ := e.method(c, "constructor")
	var args []string
	callable := !c.Abstract
	if ctor != nil {
		for _, p := range ctor.Params {
			if p.Type.Kind != hir.Optional {
				callable = false
			}
			args = append(args, "*new("+e.typ(p.Type)+")")
		}
	}
	factory := "func() any {panic(newTrap(" + strconv.Quote("classvalue.new requires a concrete zero-argument constructor: "+c.Name) + "))}"
	if callable {
		factory = "func() any {return " + e.name("new."+c.Name) + "(" + strings.Join(args, ",") + ")} "
	}
	extraFactory := ""
	if e.constructorArgs {
		extraFactory = ";" + e.name("descriptor."+c.Name) + ".ArgsFactory=" + e.argumentFactory(c, ctor)
	}
	// The factories run constructors, whose bodies may read this descriptor
	// (a dynamic property lookup's constructor slot). Assigning them in init,
	// after package variables are initialized, keeps that out of Go's static
	// initialization order, which rejects the reference as a cycle.
	e.line("var %s = classDescriptor{Name:str(%q),Parent:%s,Statics:[]jsString{%s}}", e.name("descriptor."+c.Name), tsName, parent, strings.Join(names, ","))
	e.line("func init() {%s.Factory=%s%s}", e.name("descriptor."+c.Name), factory, extraFactory)
	e.stringCoercion(c)
	if !c.Structural {
		e.line("func (self *%s) constructorDescriptor() *classDescriptor {if self==nil {panic(newRangeFault())};return self.descriptor()}", e.obj(c.Name))
	}
	if c.Scoped {
		e.line("func (self *%s) descriptor() *classDescriptor {if self==nil {return nil};return self.lexicalDescriptor}", e.obj(c.Name))
		argsFactory := ""
		if e.constructorArgs {
			argsFactory = "d.ArgsFactory=func(args *array[any]) any {return d.Factory()};"
		}
		e.line("func %s() *classDescriptor {d:=&classDescriptor{Name:str(%q)};d.Factory=func() any {v:=%s();v.lexicalDescriptor=d;return v};%s return d}", e.name("fresh.descriptor."+c.Name), tsName, e.name("new."+c.Name), argsFactory)
	} else if e.liveClasses[c.Name] {
		e.line("func (self *%s) descriptor() *classDescriptor {if self!=nil && self.viewSource!=nil {return nil};return &%s}", e.obj(c.Name), e.name("descriptor."+c.Name))
	} else {
		e.line("func (self *%s) descriptor() *classDescriptor {return &%s}", e.obj(c.Name), e.name("descriptor."+c.Name))
	}
}
