package transformer

import (
	"fmt"
	"go/ast"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// transformCritical rewrites //gompher critical [ (name) ] into a runtime
// Critical call. The name selects the lock; empty means the anonymous lock.
func (c *fileContext) transformCritical(p *directivePlan) error {
	d, ok := p.dir.(parser.CriticalDirective)
	if !ok {
		return fmt.Errorf("line %d: expected critical directive", p.line)
	}
	body, ok := d.Node.(*ast.BlockStmt)
	if !ok {
		return fmt.Errorf("line %d: critical requires a block, got %T", p.line, d.Node)
	}

	call := buildRuntimeCall(c.runtimeName, "Critical", stringLit(d.Name), buildClosure(body))
	return c.replacePlan(p, call)
}
