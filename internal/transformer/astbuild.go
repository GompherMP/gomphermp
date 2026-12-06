package transformer

import (
	"go/ast"
	"go/token"
	"strconv"
)

// This file holds pure AST constructors. Every generated identifier is built
// through the helpers here so the hygiene rules (one place to audit) hold.

func ident(name string) *ast.Ident { return &ast.Ident{Name: name} }

func intLit(v int) *ast.BasicLit {
	return &ast.BasicLit{Kind: token.INT, Value: strconv.Itoa(v)}
}

func stringLit(s string) *ast.BasicLit {
	return &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(s)}
}

func boolLit(v bool) *ast.Ident {
	if v {
		return ident("true")
	}
	return ident("false")
}

func paren(e ast.Expr) *ast.ParenExpr { return &ast.ParenExpr{X: e} }

func unary(op token.Token, x ast.Expr) *ast.UnaryExpr {
	return &ast.UnaryExpr{Op: op, X: x}
}

func binary(x ast.Expr, op token.Token, y ast.Expr) *ast.BinaryExpr {
	return &ast.BinaryExpr{X: x, Op: op, Y: y}
}

func addrOf(e ast.Expr) *ast.UnaryExpr { return unary(token.AND, e) }

func star(e ast.Expr) *ast.StarExpr { return &ast.StarExpr{X: e} }

func index(x, i ast.Expr) *ast.IndexExpr {
	return &ast.IndexExpr{X: x, Index: i}
}

func selector(x ast.Expr, name string) *ast.SelectorExpr {
	return &ast.SelectorExpr{X: x, Sel: ident(name)}
}

func call(fun ast.Expr, args ...ast.Expr) *ast.CallExpr {
	return &ast.CallExpr{Fun: fun, Args: args}
}

func conversion(typeExpr, value ast.Expr) *ast.CallExpr {
	return call(typeExpr, value)
}

func exprStmt(e ast.Expr) *ast.ExprStmt { return &ast.ExprStmt{X: e} }

func assign(tok token.Token, lhs, rhs []ast.Expr) *ast.AssignStmt {
	return &ast.AssignStmt{Lhs: lhs, Tok: tok, Rhs: rhs}
}

func define(lhs []ast.Expr, rhs ...ast.Expr) *ast.AssignStmt {
	return assign(token.DEFINE, lhs, rhs)
}

func assignOne(tok token.Token, lhs ast.Expr, rhs ast.Expr) *ast.AssignStmt {
	return assign(tok, []ast.Expr{lhs}, []ast.Expr{rhs})
}

// buildBlankUse returns `_ = name`, which keeps a synthesized private variable
// "used" for the Go compiler when the user body never touches it.
func buildBlankUse(name string) *ast.AssignStmt {
	return assignOne(token.ASSIGN, ident("_"), ident(name))
}

// buildVarDecl returns `var name T` as a declaration statement.
func buildVarDecl(name string, typeExpr ast.Expr) *ast.DeclStmt {
	return &ast.DeclStmt{Decl: &ast.GenDecl{
		Tok: token.VAR,
		Specs: []ast.Spec{&ast.ValueSpec{
			Names: []*ast.Ident{ident(name)},
			Type:  typeExpr,
		}},
	}}
}

// buildVarDeclInit returns `var name T = init`.
func buildVarDeclInit(name string, typeExpr, init ast.Expr) *ast.DeclStmt {
	return &ast.DeclStmt{Decl: &ast.GenDecl{
		Tok: token.VAR,
		Specs: []ast.Spec{&ast.ValueSpec{
			Names:  []*ast.Ident{ident(name)},
			Type:   typeExpr,
			Values: []ast.Expr{init},
		}},
	}}
}

// buildClosure returns `func() { body }`.
func buildClosure(body *ast.BlockStmt) *ast.FuncLit {
	return &ast.FuncLit{
		Type: &ast.FuncType{Params: &ast.FieldList{}},
		Body: body,
	}
}

// buildClosureWithParams returns `func(p1 T1, p2 T2, ...) { body }`.
func buildClosureWithParams(body *ast.BlockStmt, params ...ast.Expr) *ast.FuncLit {
	fields := make([]*ast.Field, 0, len(params)/2)
	for i := 0; i+1 < len(params); i += 2 {
		name, _ := params[i].(*ast.Ident)
		fields = append(fields, &ast.Field{
			Names: []*ast.Ident{name},
			Type:  params[i+1],
		})
	}
	return &ast.FuncLit{
		Type: &ast.FuncType{Params: &ast.FieldList{List: fields}},
		Body: body,
	}
}

// buildSlice returns `[]T{elems...}`.
func buildSlice(typeExpr ast.Expr, elems []ast.Expr) *ast.CompositeLit {
	return &ast.CompositeLit{
		Type: &ast.ArrayType{Elt: typeExpr},
		Elts: elems,
	}
}

// buildRuntimeExpr returns `runtimeAlias.Name`.
func buildRuntimeExpr(runtimeName, name string) ast.Expr {
	return selector(ident(runtimeName), name)
}

// buildRuntimeCallExpr returns `runtimeAlias.Name(args...)` as an expression.
func buildRuntimeCallExpr(runtimeName, name string, args ...ast.Expr) *ast.CallExpr {
	return call(buildRuntimeExpr(runtimeName, name), args...)
}

// buildRuntimeCall returns the same call as a statement.
func buildRuntimeCall(runtimeName, name string, args ...ast.Expr) *ast.ExprStmt {
	return exprStmt(buildRuntimeCallExpr(runtimeName, name, args...))
}

// methodCall returns `recv.Name(args...)`.
func methodCall(recv ast.Expr, name string, args ...ast.Expr) *ast.CallExpr {
	return call(selector(recv, name), args...)
}

// methodStmt returns `recv.Name(args...)` as a statement.
func methodStmt(recv ast.Expr, name string, args ...ast.Expr) *ast.ExprStmt {
	return exprStmt(methodCall(recv, name, args...))
}

// buildNilTaskScope builds `(*runtimeAlias.TaskScope)(nil)`.
func buildNilTaskScope(runtimeName string) ast.Expr {
	ptrType := &ast.ParenExpr{X: &ast.StarExpr{X: buildRuntimeExpr(runtimeName, "TaskScope")}}
	return call(ptrType, ident("nil"))
}

// buildThreadType builds `*runtimeAlias.Thread`.
func buildThreadType(runtimeName string) ast.Expr {
	return &ast.StarExpr{X: buildRuntimeExpr(runtimeName, "Thread")}
}

// buildTaskScopePtrType builds `*runtimeAlias.TaskScope`.
func buildTaskScopePtrType(runtimeName string) ast.Expr {
	return &ast.StarExpr{X: buildRuntimeExpr(runtimeName, "TaskScope")}
}

// cloneExpr returns a deep copy of an expression with position-less nodes.
// Needed whenever the same source expression must appear more than once in the
// generated output; sharing one node confuses go/format's layout.
func cloneExpr(e ast.Expr) ast.Expr {
	switch v := e.(type) {
	case nil:
		return nil
	case *ast.Ident:
		return &ast.Ident{Name: v.Name}
	case *ast.BasicLit:
		return &ast.BasicLit{Kind: v.Kind, Value: v.Value}
	case *ast.SelectorExpr:
		return &ast.SelectorExpr{X: cloneExpr(v.X), Sel: &ast.Ident{Name: v.Sel.Name}}
	case *ast.IndexExpr:
		return &ast.IndexExpr{X: cloneExpr(v.X), Index: cloneExpr(v.Index)}
	case *ast.IndexListExpr:
		idxs := make([]ast.Expr, len(v.Indices))
		for i, x := range v.Indices {
			idxs[i] = cloneExpr(x)
		}
		return &ast.IndexListExpr{X: cloneExpr(v.X), Indices: idxs}
	case *ast.ParenExpr:
		return &ast.ParenExpr{X: cloneExpr(v.X)}
	case *ast.StarExpr:
		return &ast.StarExpr{X: cloneExpr(v.X)}
	case *ast.UnaryExpr:
		return &ast.UnaryExpr{Op: v.Op, X: cloneExpr(v.X)}
	case *ast.BinaryExpr:
		return &ast.BinaryExpr{X: cloneExpr(v.X), Op: v.Op, Y: cloneExpr(v.Y)}
	case *ast.CallExpr:
		args := make([]ast.Expr, len(v.Args))
		for i, a := range v.Args {
			args[i] = cloneExpr(a)
		}
		return &ast.CallExpr{Fun: cloneExpr(v.Fun), Args: args}
	case *ast.CompositeLit:
		elts := make([]ast.Expr, len(v.Elts))
		for i, x := range v.Elts {
			elts[i] = cloneExpr(x)
		}
		return &ast.CompositeLit{Type: cloneExpr(v.Type), Elts: elts}
	case *ast.ArrayType:
		return &ast.ArrayType{Len: cloneExpr(v.Len), Elt: cloneExpr(v.Elt)}
	case *ast.MapType:
		return &ast.MapType{Key: cloneExpr(v.Key), Value: cloneExpr(v.Value)}
	case *ast.ChanType:
		return &ast.ChanType{Dir: v.Dir, Value: cloneExpr(v.Value)}
	case *ast.FuncType:
		return &ast.FuncType{
			Params:  cloneFieldList(v.Params),
			Results: cloneFieldList(v.Results),
		}
	case *ast.InterfaceType:
		return &ast.InterfaceType{Methods: cloneFieldList(v.Methods)}
	case *ast.StructType:
		return &ast.StructType{Fields: cloneFieldList(v.Fields)}
	case *ast.Ellipsis:
		return &ast.Ellipsis{Elt: cloneExpr(v.Elt)}
	default:
		return e
	}
}

func cloneFieldList(list *ast.FieldList) *ast.FieldList {
	if list == nil {
		return nil
	}
	out := &ast.FieldList{}
	for _, f := range list.List {
		names := make([]*ast.Ident, len(f.Names))
		for i, n := range f.Names {
			names[i] = &ast.Ident{Name: n.Name}
		}
		out.List = append(out.List, &ast.Field{Names: names, Type: cloneExpr(f.Type)})
	}
	return out
}
