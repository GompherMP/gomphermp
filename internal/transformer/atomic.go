package transformer

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformAtomic dispatches //gompher atomic to the type-specific runtime
// helper. The target's type and addressability come from the single go/types
// snapshot, so `m[k]` is accepted and a constant or `string` is rejected.
func (c *fileContext) transformAtomic(p *directivePlan) error {
	d, ok := p.dir.(parser.AtomicDirective)
	if !ok {
		return fmt.Errorf("line %d: expected atomic directive", p.line)
	}

	mode := d.Mode
	switch node := d.Node.(type) {
	case *ast.IncDecStmt:
		if mode == "" {
			mode = "update"
		}
		if mode != "update" {
			return fmt.Errorf("line %d: atomic %s requires an assignment", p.line, mode)
		}
		return c.atomicUpdate(p, node.X, incDecFunction(node.Tok), intLit(1))

	case *ast.AssignStmt:
		switch mode {
		case "read":
			return c.atomicRead(p, node)
		case "write":
			return c.atomicWrite(p, node)
		case "update":
			return c.atomicUpdateAssign(p, node)
		case "":
			if node.Tok == token.DEFINE {
				return c.atomicRead(p, node)
			}
			if fn, ok := updateFunction(node.Tok); ok {
				if len(node.Lhs) != 1 || len(node.Rhs) != 1 {
					return fmt.Errorf("line %d: atomic update requires a single-target assignment", p.line)
				}
				return c.atomicUpdate(p, node.Lhs[0], fn, node.Rhs[0])
			}
			if node.Tok == token.ASSIGN {
				return c.atomicWrite(p, node)
			}
			return fmt.Errorf("line %d: unsupported atomic statement %s", p.line, node.Tok)
		default:
			return fmt.Errorf("line %d: unknown atomic mode %q", p.line, d.Mode)
		}
	default:
		return fmt.Errorf("line %d: atomic requires an assignment or increment/decrement, got %T", p.line, d.Node)
	}
}

func incDecFunction(tok token.Token) string {
	if tok == token.DEC {
		return "Sub"
	}
	return "Add"
}

func updateFunction(tok token.Token) (string, bool) {
	switch tok {
	case token.ADD_ASSIGN:
		return "Add", true
	case token.SUB_ASSIGN:
		return "Sub", true
	case token.MUL_ASSIGN:
		return "Mul", true
	case token.QUO_ASSIGN:
		return "Div", true
	case token.AND_ASSIGN:
		return "And", true
	case token.OR_ASSIGN:
		return "Or", true
	case token.XOR_ASSIGN:
		return "Xor", true
	}
	return "", false
}

func (c *fileContext) atomicUpdateAssign(p *directivePlan, stmt *ast.AssignStmt) error {
	fn, ok := updateFunction(stmt.Tok)
	if !ok {
		return fmt.Errorf("line %d: unsupported atomic update operator %s", p.line, stmt.Tok)
	}
	if len(stmt.Lhs) != 1 || len(stmt.Rhs) != 1 {
		return fmt.Errorf("line %d: atomic update requires a single-target assignment", p.line)
	}
	return c.atomicUpdate(p, stmt.Lhs[0], fn, stmt.Rhs[0])
}

// atomicUpdate rewrites x++, x--, x += e, ... into Atomic<Fn><Type>(&x, e).
func (c *fileContext) atomicUpdate(p *directivePlan, target ast.Expr, fn string, value ast.Expr) error {
	suffix, err := c.atomicTypeSuffix(target, p.line)
	if err != nil {
		return err
	}
	call := buildRuntimeCallExpr(c.runtimeName, "Atomic"+fn+suffix, addrOf(target), value)
	return c.replacePlan(p, exprStmt(call))
}

func (c *fileContext) atomicWrite(p *directivePlan, stmt *ast.AssignStmt) error {
	if stmt.Tok != token.ASSIGN || len(stmt.Lhs) != 1 || len(stmt.Rhs) != 1 {
		return fmt.Errorf("line %d: atomic write requires a simple `x = e` assignment", p.line)
	}
	suffix, err := c.atomicTypeSuffix(stmt.Lhs[0], p.line)
	if err != nil {
		return err
	}
	call := buildRuntimeCallExpr(c.runtimeName, "AtomicStore"+suffix, addrOf(stmt.Lhs[0]), stmt.Rhs[0])
	return c.replacePlan(p, exprStmt(call))
}

func (c *fileContext) atomicRead(p *directivePlan, stmt *ast.AssignStmt) error {
	if stmt.Tok != token.ASSIGN && stmt.Tok != token.DEFINE {
		return fmt.Errorf("line %d: atomic read requires `v = x` or `v := x`", p.line)
	}
	if len(stmt.Lhs) != 1 || len(stmt.Rhs) != 1 {
		return fmt.Errorf("line %d: atomic read requires a single-target assignment", p.line)
	}
	suffix, err := c.atomicTypeSuffix(stmt.Rhs[0], p.line)
	if err != nil {
		return err
	}
	stmt.Rhs[0] = buildRuntimeCallExpr(c.runtimeName, "AtomicLoad"+suffix, addrOf(stmt.Rhs[0]))
	return nil
}

// atomicTypeSuffix maps the target's type to the runtime helper suffix and
// validates addressability. Named types are rejected instead of emitting a
// pointer conversion that would not type-check.
func (c *fileContext) atomicTypeSuffix(target ast.Expr, line int) (string, error) {
	if !c.pkgInfo.addressable(target) {
		return "", fmt.Errorf("line %d: atomic target %s is not addressable", line, exprString(target))
	}
	t, ok := c.pkgInfo.exprType(target)
	if !ok {
		return "", fmt.Errorf("line %d: cannot resolve the type of the atomic target", line)
	}
	t = types.Unalias(t)
	name := types.TypeString(t, func(*types.Package) string { return "" })
	switch name {
	case "int":
		return "Int", nil
	case "int32":
		return "Int32", nil
	case "int64":
		return "Int64", nil
	case "uint":
		return "Uint", nil
	case "uint32":
		return "Uint32", nil
	case "uint64":
		return "Uint64", nil
	case "uintptr":
		return "Uintptr", nil
	case "float32":
		return "Float32", nil
	case "float64":
		return "Float64", nil
	default:
		return "", fmt.Errorf("line %d: atomic operations are not supported on type %s", line, name)
	}
}

func exprString(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return exprString(v.X) + "." + v.Sel.Name
	case *ast.IndexExpr:
		return exprString(v.X) + "[...]"
	case *ast.StarExpr:
		return "*" + exprString(v.X)
	}
	return fmt.Sprintf("%T", e)
}
