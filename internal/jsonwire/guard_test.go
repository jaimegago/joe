package jsonwire

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// bypassAllowed lists the functions that may write response bytes without
// going through this package, keyed "<repo-relative file>:<func>". Each entry
// says why. Adding one is a claim that the bytes are not a JSON body under
// /api/, or that they were already marshaled by jsonwire.
var bypassAllowed = map[string]string{
	// SSE framing: the data line is produced by jsonwire.Marshal one line up.
	"internal/api/tasks_stream.go:event": "frames a payload already marshaled by jsonwire.Marshal",
	// The metrics middleware's ResponseWriter wrapper forwards bytes others wrote.
	"internal/observability/http_metrics.go:Write": "pass-through of a wrapped ResponseWriter",
}

// TestResponseBodiesGoThroughJSONWire is the structural half of the list-field
// contract (docs/public/api-reference/_index.md § Conventions). The encoder
// renders nil slices as [], but only for bodies that reach it. So every Go file
// under cmd/, internal/ and joecored/ that handles an http.ResponseWriter is
// scanned, and a direct body write — json.NewEncoder, a Write/WriteString
// method call, fmt.Fprint*, io.WriteString or io.Copy* — fails this test unless
// its function is listed in bypassAllowed. A route added later, in any
// package, either calls the package's writeJSON (and inherits the contract) or
// fails here.
func TestResponseBodiesGoThroughJSONWire(t *testing.T) {
	root := filepath.Join("..", "..")
	var violations []string
	seen := map[string]bool{}
	for _, dir := range []string{"cmd", "internal", "joecored"} {
		base := filepath.Join(root, dir)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if path == base {
					return fs.SkipDir // joecored/ may not exist
				}
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "internal/jsonwire/") {
				return nil
			}
			for _, v := range scanFile(t, path, rel) {
				if _, ok := bypassAllowed[v.key]; ok {
					seen[v.key] = true
					continue
				}
				violations = append(violations, v.String())
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	sort.Strings(violations)
	for _, v := range violations {
		t.Errorf("response body written around jsonwire: %s\n"+
			"\twrite JSON with the package's writeJSON (internal/api, internal/auth) or jsonwire.Encode,\n"+
			"\tso empty lists reach the wire as [] (docs/public/api-reference/_index.md § Conventions)", v)
	}
	for key := range bypassAllowed {
		if !seen[key] {
			t.Errorf("bypassAllowed entry %q matched nothing; remove it", key)
		}
	}
}

type bypass struct {
	key  string // file:func
	pos  token.Position
	call string
}

func (b bypass) String() string {
	return b.pos.String() + " " + b.call + " in " + b.key
}

func scanFile(t *testing.T, path, rel string) []bypass {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if !mentionsResponseWriter(f) {
		return nil
	}
	var out []bypass
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if name, ok := bodyWrite(call); ok {
				out = append(out, bypass{
					key:  rel + ":" + fn.Name.Name,
					pos:  fset.Position(call.Pos()),
					call: name,
				})
			}
			return true
		})
	}
	return out
}

func mentionsResponseWriter(f *ast.File) bool {
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "http" && sel.Sel.Name == "ResponseWriter" {
				found = true
			}
		}
		return !found
	})
	return found
}

// bodyWrite reports whether call writes bytes to a writer directly.
func bodyWrite(call *ast.CallExpr) (string, bool) {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	method := sel.Sel.Name
	if pkg, ok := sel.X.(*ast.Ident); ok {
		switch pkg.Name + "." + method {
		case "json.NewEncoder", "fmt.Fprint", "fmt.Fprintf", "fmt.Fprintln",
			"io.WriteString", "io.Copy", "io.CopyN", "io.CopyBuffer":
			return pkg.Name + "." + method, true
		}
	}
	switch method {
	case "Write", "WriteString":
		return "." + method, true
	}
	return "", false
}
