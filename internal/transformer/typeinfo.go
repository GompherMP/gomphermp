package transformer

import (
	"fmt"
	"go/ast"
	"go/importer"
	goparser "go/parser"
	"go/token"
	"go/types"
	"path"
	"strconv"
	"strings"

	"github.com/gomphermp/gomphermp/internal/parser"
)

// packageInfo is the single go/types snapshot shared by every transform in one
// package. It is computed exactly once, before any AST mutation, so every
// directive resolves variables and types against the original program.
type packageInfo struct {
	fset *token.FileSet
	pkg  *types.Package
	info *types.Info

	// mutexSerial numbers generated reduction mutexes across the whole package
	// so their package-level declarations stay unique in multi-file builds.
	mutexSerial int
}

func (p *packageInfo) newMutexName() string {
	p.mutexSerial++
	return fmt.Sprintf("__gmp_mu_%d", p.mutexSerial)
}

// typecheck runs go/types once over every file of the package. Partial type
// errors are tolerated: the transformer only fails when a directive actually
// needs a type that the checker could not determine. This is what lets it
// resolve package-level variables declared after a function and variables
// declared in sibling files (when TransformPackage is used).
func typecheck(results []*parser.ParseResult) (*packageInfo, error) {
	var fset *token.FileSet
	var files []*ast.File
	name := ""

	for _, r := range results {
		if r == nil || r.File == nil {
			continue
		}
		if fset == nil {
			fset = r.FileSet
			name = r.File.Name.Name
		}
		files = append(files, r.File)
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("transformer: no files to type-check")
	}
	if fset == nil {
		fset = token.NewFileSet()
	}

	info := &types.Info{
		Defs:       make(map[*ast.Ident]types.Object),
		Uses:       make(map[*ast.Ident]types.Object),
		Scopes:     make(map[ast.Node]*types.Scope),
		Types:      make(map[ast.Expr]types.TypeAndValue),
		Implicits:  make(map[ast.Node]types.Object),
		Selections: make(map[*ast.SelectorExpr]*types.Selection),
	}
	conf := types.Config{
		Importer: importer.Default(),
		Error:    func(error) {}, // keep the partial info the checker produced
	}
	pkg, _ := conf.Check(name, fset, files, info)
	if pkg == nil {
		return nil, fmt.Errorf("transformer: type-checking produced no package")
	}
	return &packageInfo{fset: fset, pkg: pkg, info: info}, nil
}

// qualifierFor returns a types.Qualifier bound to one source file. It returns
// "" for the current package so local named types print as MyStruct (not
// main.MyStruct), and the exact local import alias otherwise.
func (p *packageInfo) qualifierFor(file *ast.File) types.Qualifier {
	aliases := p.importAliases(file)
	return func(tp *types.Package) string {
		if tp == nil {
			return ""
		}
		if tp == p.pkg || tp.Path() == p.pkg.Path() {
			return ""
		}
		if alias, ok := aliases[tp.Path()]; ok {
			return alias
		}
		return tp.Name()
	}
}

// importAliases maps import path -> local name used in file.
func (p *packageInfo) importAliases(file *ast.File) map[string]string {
	aliases := make(map[string]string)
	for _, imp := range file.Imports {
		if imp.Path == nil {
			continue
		}
		importPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if imp.Name != nil {
			if imp.Name.Name == "_" || imp.Name.Name == "." {
				continue
			}
			aliases[importPath] = imp.Name.Name
			continue
		}
		if obj, ok := p.info.Implicits[imp].(*types.PkgName); ok {
			aliases[importPath] = obj.Name()
			continue
		}
		aliases[importPath] = path.Base(importPath)
	}
	return aliases
}

// innermostScope returns the types.Scope lexical scope of the current file
// that contains pos. It searches only nodes of c.result.File, so it remains
// correct even when a caller built the package's ParseResults with separate
// token.FileSets (the parser's recommended shared FileSet is still preferred,
// but the transformer does not depend on it for scope lookup).
//
// A function's scope is recorded by go/types under its *ast.FuncType, whose
// End() stops at the parameter list rather than the body; the body end is
// therefore substituted explicitly.
func (c *fileContext) innermostScope(pos token.Pos) *types.Scope {
	bodyEnd := make(map[*ast.FuncType]token.Pos)
	ast.Inspect(c.result.File, func(n ast.Node) bool {
		switch fn := n.(type) {
		case *ast.FuncDecl:
			if fn.Body != nil {
				bodyEnd[fn.Type] = fn.Body.End()
			}
		case *ast.FuncLit:
			if fn.Body != nil {
				bodyEnd[fn.Type] = fn.Body.End()
			}
		}
		return true
	})

	var best *types.Scope
	var bestSpan token.Pos = -1
	ast.Inspect(c.result.File, func(n ast.Node) bool {
		if n == nil {
			return true
		}
		sc, ok := c.pkgInfo.info.Scopes[n]
		if !ok || sc == nil {
			return true
		}
		start, end := n.Pos(), n.End()
		if ft, ok := n.(*ast.FuncType); ok {
			if be, ok := bodyEnd[ft]; ok {
				end = be
			}
		}
		if start == token.NoPos || end == token.NoPos {
			return true
		}
		if start <= pos && pos <= end {
			span := end - start
			if best == nil || span < bestSpan {
				best, bestSpan = sc, span
			}
		}
		return true
	})
	if best != nil {
		return best
	}
	return c.pkgInfo.pkg.Scope()
}

// lookupVarInScope resolves name from an already-selected lexical scope and
// insists on a *types.Var. LookupParent is tried with pos first (normal
// lexical lookup); the second attempt without a position is what allows
// package-level variables declared after the enclosing function — including
// those declared in a sibling file — to resolve.
func (p *packageInfo) lookupVarInScope(sc *types.Scope, name string, pos token.Pos) (*types.Var, error) {
	if sc == nil {
		sc = p.pkg.Scope()
	}
	if obj := p.lookupInScope(sc, name, pos); obj != nil {
		if v, ok := obj.(*types.Var); ok && !v.IsField() {
			return v, nil
		}
		return nil, fmt.Errorf("%q is not a variable", name)
	}
	if obj := p.lookupInScope(sc, name, token.NoPos); obj != nil {
		if v, ok := obj.(*types.Var); ok && !v.IsField() {
			return v, nil
		}
		return nil, fmt.Errorf("%q is not a variable", name)
	}
	return nil, fmt.Errorf("cannot resolve variable %q (is it in scope?)", name)
}

func (p *packageInfo) lookupInScope(sc *types.Scope, name string, pos token.Pos) types.Object {
	_, obj := sc.LookupParent(name, pos)
	return obj
}

// typeExprFor renders t as an AST type expression using qual.
func (p *packageInfo) typeExprFor(t types.Type, qual types.Qualifier) (ast.Expr, error) {
	if t == nil {
		return nil, fmt.Errorf("type is unresolved")
	}
	if basic, ok := t.(*types.Basic); ok && basic.Kind() == types.Invalid {
		return nil, fmt.Errorf("type is invalid")
	}
	text := types.TypeString(t, qual)
	if text == "" || strings.Contains(text, "invalid type") {
		return nil, fmt.Errorf("type %q is unresolved", text)
	}
	expr, err := goparser.ParseExpr(text)
	if err != nil {
		return nil, fmt.Errorf("cannot express type %q: %w", text, err)
	}
	return expr, nil
}

// typeExprOfVarInScope resolves name from sc and renders its declared type.
func (p *packageInfo) typeExprOfVarInScope(sc *types.Scope, name string, pos token.Pos, qual types.Qualifier) (ast.Expr, types.Type, error) {
	v, err := p.lookupVarInScope(sc, name, pos)
	if err != nil {
		return nil, nil, err
	}
	expr, err := p.typeExprFor(v.Type(), qual)
	if err != nil {
		return nil, nil, fmt.Errorf("variable %q: %w", name, err)
	}
	return expr, v.Type(), nil
}

// exprType returns the type go/types assigned to expr.
func (p *packageInfo) exprType(expr ast.Expr) (types.Type, bool) {
	if expr == nil {
		return nil, false
	}
	if tv, ok := p.info.Types[expr]; ok && tv.Type != nil {
		return tv.Type, true
	}
	// Defining identifiers (the LHS of `:=`) are recorded in Defs rather than
	// Types, so fall back to the object for them.
	if id, ok := expr.(*ast.Ident); ok {
		if obj := p.info.Defs[id]; obj != nil && obj.Type() != nil {
			return obj.Type(), true
		}
		if obj := p.info.Uses[id]; obj != nil && obj.Type() != nil {
			return obj.Type(), true
		}
	}
	return nil, false
}

// addressable reports whether expr can have its address taken, according to
// go/types (not a syntactic guess). This is what makes atomic x vs m[k]
// correct: m[k] is addressable, a constant is not.
func (p *packageInfo) addressable(expr ast.Expr) bool {
	if expr == nil {
		return false
	}
	tv, ok := p.info.Types[expr]
	return ok && tv.Addressable()
}

// integerType reports whether t's underlying type is an integer type and
// returns the rendered type name (using qual).
func (p *packageInfo) integerTypeName(t types.Type, qual types.Qualifier) (string, error) {
	if t == nil {
		return "", fmt.Errorf("loop variable type is unresolved")
	}
	basic, ok := t.Underlying().(*types.Basic)
	if !ok || basic.Info()&types.IsInteger == 0 {
		return "", fmt.Errorf("loop variable must have an integer type, got %s", types.TypeString(t, qual))
	}
	return types.TypeString(t, qual), nil
}
