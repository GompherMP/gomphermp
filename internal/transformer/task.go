package transformer

import (
	"fmt"
	"go/ast"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformTask rewrites //gompher task. The task is attached to the nearest
// TaskScope, else the nearest Thread, else a nil TaskScope (which is nil-safe
// and runs synchronously outside any parallel region).
func (c *fileContext) transformTask(p *directivePlan) error {
	d, ok := p.dir.(parser.TaskDirective)
	if !ok {
		return fmt.Errorf("line %d: expected task directive", p.line)
	}
	body, ok := d.Node.(*ast.BlockStmt)
	if !ok {
		return fmt.Errorf("line %d: task requires a block, got %T", p.line, d.Node)
	}

	data, err := c.gatherDataClauses(p)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	stmts := data.regionDecls(true)
	stmts = append(stmts, body.List...)
	closure := buildClosureWithParams(
		&ast.BlockStmt{List: stmts},
		ident(p.scopeVar), buildTaskScopePtrType(c.runtimeName),
	)

	receiver := c.taskReceiver(p)
	deps, hasDeps, err := c.buildDependSlice(p, d.Clauses)
	if err != nil {
		return fmt.Errorf("line %d: %w", p.line, err)
	}

	ifClause, hasIf := findIf(d.Clauses)

	var call ast.Expr
	if hasDeps {
		if hasIf {
			call = methodCall(receiver, "TaskWithDependIf", ifClause.Expr, deps, closure)
		} else {
			call = methodCall(receiver, "TaskWithDepend", deps, closure)
		}
	} else {
		if hasIf {
			call = methodCall(receiver, "TaskIf", ifClause.Expr, closure)
		} else {
			call = methodCall(receiver, "Task", closure)
		}
	}

	repl := append(data.captures(), exprStmt(call))
	return c.replacePlanWithBlock(p, repl)
}

// buildDependSlice builds []runtime.Dep{runtime.In(&e), runtime.Out(&e), ...}.
func (c *fileContext) buildDependSlice(p *directivePlan, clauses []parser.Clause) (ast.Expr, bool, error) {
	var elems []ast.Expr
	for _, dep := range dependClauses(clauses) {
		fn := "In"
		switch dep.Type {
		case "out":
			fn = "Out"
		case "inout":
			fn = "InOut"
		}
		for _, expr := range dep.Exprs {
			if expr == nil {
				continue
			}
			// Depend expressions are parsed out of the directive comment, so they
			// are not part of the type-checked AST; use a syntactic check here.
			if !syntacticallyAddressable(expr) {
				return nil, false, fmt.Errorf("depend(%s): %s is not addressable", dep.Type, exprString(expr))
			}
			elems = append(elems, buildRuntimeCallExpr(c.runtimeName, fn, addrOf(expr)))
		}
	}
	if len(elems) == 0 {
		return nil, false, nil
	}
	depType := buildRuntimeExpr(c.runtimeName, "Dep")
	return buildSlice(depType, elems), true, nil
}

func syntacticallyAddressable(e ast.Expr) bool {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name != "_"
	case *ast.SelectorExpr, *ast.IndexExpr, *ast.StarExpr:
		return true
	case *ast.ParenExpr:
		return syntacticallyAddressable(v.X)
	}
	return false
}

// transformTaskgroup rewrites //gompher taskgroup. It uses the nearest task
// scope, else the nearest thread, else the package-level Taskgroup.
func (c *fileContext) transformTaskgroup(p *directivePlan) error {
	d, ok := p.dir.(parser.TaskgroupDirective)
	if !ok {
		return fmt.Errorf("line %d: expected taskgroup directive", p.line)
	}
	body, ok := d.Node.(*ast.BlockStmt)
	if !ok {
		return fmt.Errorf("line %d: taskgroup requires a block, got %T", p.line, d.Node)
	}
	closure := buildClosureWithParams(
		body,
		ident(p.scopeVar), buildTaskScopePtrType(c.runtimeName),
	)

	var call ast.Expr
	switch {
	case p.enclosingScopeVar != "":
		call = methodCall(ident(p.enclosingScopeVar), "Taskgroup", closure)
	case p.enclosingThreadVar != "":
		call = methodCall(ident(p.enclosingThreadVar), "Taskgroup", closure)
	default:
		call = buildRuntimeCallExpr(c.runtimeName, "Taskgroup", closure)
	}
	return c.replacePlan(p, exprStmt(call))
}
