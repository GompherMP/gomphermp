package transformer

import (
	"fmt"
	"go/ast"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformMaster rewrites //gompher master into the enclosing Thread's Master
// method, which runs the body only on thread 0 and has no implicit barrier.
func (c *fileContext) transformMaster(p *directivePlan) error {
	d, ok := p.dir.(parser.MasterDirective)
	if !ok {
		return fmt.Errorf("line %d: expected master directive", p.line)
	}
	body, ok := d.Node.(*ast.BlockStmt)
	if !ok {
		return fmt.Errorf("line %d: master requires a block, got %T", p.line, d.Node)
	}
	if p.enclosingThreadVar == "" {
		return fmt.Errorf("line %d: //gompher master must appear inside a //gompher parallel region", p.line)
	}

	closure := buildClosure(body)
	return c.replacePlan(p, methodStmt(ident(p.enclosingThreadVar), "Master", closure))
}
