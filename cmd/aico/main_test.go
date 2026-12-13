package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSplitTargets(t *testing.T) {
	tests := map[string]string{
		"":                       "",
		"spine1":                 "spine1",
		"spine1,leaf1":           "spine1 leaf1",
		" spine1 , leaf1 ,,":     "spine1 leaf1",
		"spine1,spine2,leaf1, ,": "spine1 spine2 leaf1",
	}
	for list, want := range tests {
		if got := strings.Join(splitTargets(list), " "); got != want {
			t.Errorf("splitTargets(%q) = %q, want %q", list, got, want)
		}
	}
}

// aicoPackages are the directories of the code that aico is made of, besides the gNMI
// client itself.
var aicoPackages = []string{
	".",
	"../../internal/advisor",
	"../../internal/ai",
	"../../internal/sensor",
}

// TestAicoHasNoCodeThatWritesToARouter keeps aico to proposing. In this repository a
// router is written to through gnmiclient.Writer, which the fabric package opens with
// gnmiclient.DialWriter. The code of aico must not import that package and must not name
// the writer: the read-only gnmiclient.Client is all it may hold.
func TestAicoHasNoCodeThatWritesToARouter(t *testing.T) {
	for _, dir := range aicoPackages {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no Go files in %s: the list of packages is out of date", dir)
		}

		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}

			fset := token.NewFileSet()
			parsed, err := parser.ParseFile(fset, file, nil, 0)
			if err != nil {
				t.Fatal(err)
			}

			for _, imported := range parsed.Imports {
				path, _ := strconv.Unquote(imported.Path.Value)
				if strings.HasSuffix(path, "/internal/fabric") {
					t.Errorf("%s imports %s, the package that writes to the routers", file, path)
				}
				if strings.HasSuffix(path, "/internal/gnmiclient") && imported.Name != nil {
					t.Errorf("%s imports the gNMI client under another name, which hides it from this test", file)
				}
			}

			ast.Inspect(parsed, func(node ast.Node) bool {
				selector, ok := node.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				pkg, ok := selector.X.(*ast.Ident)
				if ok && pkg.Name == "gnmiclient" && (selector.Sel.Name == "Writer" || selector.Sel.Name == "DialWriter") {
					t.Errorf("%s names gnmiclient.%s, which can write to a router", fset.Position(selector.Pos()), selector.Sel.Name)
				}
				return true
			})
		}
	}
}
