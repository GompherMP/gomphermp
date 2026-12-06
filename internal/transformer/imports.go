package transformer

import (
	"go/ast"
	"go/token"
	"strconv"
)

const (
	// runtimeImportPath is the import path of the gomphermp runtime that
	// transformed programs link against.
	runtimeImportPath = "github.com/gomphermp/gomphermp/pkg/runtime"

	// runtimeAlias is the dedicated alias used for the runtime. It can never
	// collide with a user's import of the standard library package "runtime".
	runtimeAlias = "__gompher_rt"

	// syncImportPath backs the per-directive reduction mutex.
	syncImportPath = "sync"

	// syncAlias is the dedicated alias used for sync, so a reduction mutex can
	// never collide with (or contend with) the user's own imports.
	syncAlias = "__gompher_sync"
)

// hasImportUnderName reports whether file already imports importPath under the
// exact local name alias. An unaliased import is bound to the package's declared
// name, which is never one of the reserved __gompher_* aliases.
func hasImportUnderName(file *ast.File, importPath, alias string) bool {
	for _, imp := range file.Imports {
		if imp.Path == nil || imp.Name == nil || imp.Name.Name != alias {
			continue
		}
		path, err := strconv.Unquote(imp.Path.Value)
		if err == nil && path == importPath {
			return true
		}
	}
	return false
}

// addImport appends a dedicated import declaration. A new GenDecl is used rather
// than mutating an existing one, so no synthetic Lparen/Rparen token position is
// ever invented (which would make go/printer lay out the file against a
// non-existent source line).
func addImport(file *ast.File, alias, importPath string) {
	spec := &ast.ImportSpec{
		Name: ident(alias),
		Path: &ast.BasicLit{Kind: token.STRING, Value: strconv.Quote(importPath)},
	}
	decl := &ast.GenDecl{
		Tok:   token.IMPORT,
		Specs: []ast.Spec{spec},
	}
	insertDeclAfterImports(file, decl)
	file.Imports = append(file.Imports, spec)
}

// insertDeclAfterImports inserts decl immediately after the last existing
// import declaration, keeping imports at the top of the file.
func insertDeclAfterImports(file *ast.File, decl ast.Decl) {
	idx := 0
	for i, existing := range file.Decls {
		if gd, ok := existing.(*ast.GenDecl); ok && gd.Tok == token.IMPORT {
			idx = i + 1
		}
	}
	file.Decls = append(file.Decls, nil)
	copy(file.Decls[idx+1:], file.Decls[idx:])
	file.Decls[idx] = decl
}

// addPackageMutex declares `var name syncAlias.Mutex` at package scope. A
// package-level mutex is shared by every goroutine and every invocation of the
// directive, which is exactly what a reduction needs, including a bare `for`
// nested inside a parallel region where a local declaration would be per
// goroutine.
func addPackageMutex(file *ast.File, name, syncName string) {
	decl := &ast.GenDecl{
		Tok: token.VAR,
		Specs: []ast.Spec{&ast.ValueSpec{
			Names: []*ast.Ident{ident(name)},
			Type:  selector(ident(syncName), "Mutex"),
		}},
	}
	insertDeclAfterImports(file, decl)
}
