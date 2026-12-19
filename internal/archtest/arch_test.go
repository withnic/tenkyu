package archtest

import (
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var archRoot = flag.String("arch-root", "", "repository root to inspect instead of the current module")

type ruleSet struct {
	imports []string
	stdout  bool
}

var coreRules = ruleSet{
	imports: []string{
		"database/sql",
		"github.com/jackc/pgx",
		"github.com/jmoiron/sqlx",
		"github.com/mattn/go-sqlite3",
		"github.com/spf13/cobra",
		"github.com/spf13/pflag",
		"github.com/wailsapp/wails",
		"gorm.io/gorm",
		"io/fs",
		"io/ioutil",
		"log",
		"log/slog",
		"modernc.org/sqlite",
		"net",
		"os",
		"path",
		"path/filepath",
		"syscall",
	},
	stdout: true,
}

var presentationRules = ruleSet{
	imports: []string{
		"database/sql",
		"github.com/jackc/pgx",
		"github.com/jmoiron/sqlx",
		"github.com/mattn/go-sqlite3",
		"gorm.io/gorm",
		"modernc.org/sqlite",
		"os/exec",
	},
}

type violation struct {
	path    string
	line    int
	message string
}

func (v violation) String() string {
	return fmt.Sprintf("%s:%d: %s", v.path, v.line, v.message)
}

func TestArchitecture(t *testing.T) {
	root := *archRoot
	if root == "" {
		root = filepath.Join("..", "..")
	}
	if err := Check(root); err != nil {
		t.Fatal(err)
	}
}

// Check reports dependency-rule violations under root.
func Check(root string) error {
	coreFiles, err := coreTargets(root)
	if err != nil {
		return err
	}
	presentationFiles, err := presentationTargets(root)
	if err != nil {
		return err
	}
	var violations []violation
	if len(coreFiles) == 0 {
		violations = append(violations, violation{path: "internal/features", message: "no Core targets (service.go/model.go)"})
	}
	if len(presentationFiles) == 0 {
		violations = append(violations, violation{path: "internal/presentation", message: "no Presentation targets"})
	}
	for _, path := range coreFiles {
		found, err := checkFile(root, path, coreRules)
		if err != nil {
			return err
		}
		violations = append(violations, found...)
	}
	for _, path := range presentationFiles {
		found, err := checkFile(root, path, presentationRules)
		if err != nil {
			return err
		}
		violations = append(violations, found...)
	}
	if len(violations) == 0 {
		return nil
	}
	lines := make([]string, len(violations))
	for i, v := range violations {
		lines[i] = v.String()
	}
	return fmt.Errorf("architecture violations:\n%s", strings.Join(lines, "\n"))
}

func coreTargets(root string) ([]string, error) {
	var files []string
	featuresRoot := filepath.Join(root, "internal", "features")
	err := walkGoFiles(featuresRoot, func(relative string) bool {
		parts := strings.Split(relative, "/")
		if len(parts) != 2 {
			return false
		}
		switch parts[1] {
		case "repository.go", "handler.go":
			return false
		}
		return true
	}, &files)
	if err != nil {
		return nil, err
	}
	if err := walkGoFiles(filepath.Join(root, "internal", "core"), func(string) bool { return true }, &files); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func presentationTargets(root string) ([]string, error) {
	var files []string
	for _, dir := range []string{
		filepath.Join(root, "internal", "presentation"),
		filepath.Join(root, "internal", "cli"),
		filepath.Join(root, "internal", "transport", "http"),
	} {
		if err := walkGoFiles(dir, func(string) bool { return true }, &files); err != nil {
			return nil, err
		}
	}
	featuresRoot := filepath.Join(root, "internal", "features")
	if err := walkGoFiles(featuresRoot, func(relative string) bool {
		parts := strings.Split(relative, "/")
		return len(parts) == 2 && parts[1] == "handler.go"
	}, &files); err != nil {
		return nil, err
	}
	sort.Strings(files)
	return files, nil
}

func walkGoFiles(root string, match func(string) bool, files *[]string) error {
	info, err := os.Stat(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	return filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if match(filepath.ToSlash(relative)) {
			*files = append(*files, path)
		}
		return nil
	})
}

func checkFile(root, path string, rules ruleSet) ([]violation, error) {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, path, nil, parser.AllErrors)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return nil, err
	}
	relative = filepath.ToSlash(relative)
	localNames := make(map[string]string)
	dotImports := make(map[string]bool)
	var violations []violation
	for _, spec := range parsed.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		if isForbidden(importPath, rules.imports) {
			violations = append(violations, violation{
				path:    relative,
				line:    fset.Position(spec.Pos()).Line,
				message: "forbidden import " + strconv.Quote(importPath),
			})
		}
		name := pathpkg.Base(importPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		if name == "." {
			dotImports[importPath] = true
		}
		if name != "_" && name != "." {
			localNames[name] = importPath
		}
	}
	if rules.stdout {
		ast.Inspect(parsed, func(node ast.Node) bool {
			switch current := node.(type) {
			case *ast.CallExpr:
				if ident, ok := current.Fun.(*ast.Ident); ok {
					name := ident.Name
					switch {
					case name == "print" || name == "println":
						violations = append(violations, violation{
							path:    relative,
							line:    fset.Position(current.Pos()).Line,
							message: "standard output " + name,
						})
					case dotImports["fmt"] && strings.HasPrefix(name, "Print"):
						violations = append(violations, violation{
							path:    relative,
							line:    fset.Position(current.Pos()).Line,
							message: "standard output fmt." + name,
						})
					}
				}
			case *ast.SelectorExpr:
				ident, ok := current.X.(*ast.Ident)
				if !ok {
					return true
				}
				switch localNames[ident.Name] {
				case "fmt":
					if strings.HasPrefix(current.Sel.Name, "Print") {
						violations = append(violations, violation{
							path:    relative,
							line:    fset.Position(current.Pos()).Line,
							message: "standard output fmt." + current.Sel.Name,
						})
					}
				case "os":
					if current.Sel.Name == "Stdout" || current.Sel.Name == "Stderr" {
						violations = append(violations, violation{
							path:    relative,
							line:    fset.Position(current.Pos()).Line,
							message: "standard output os." + current.Sel.Name,
						})
					}
				}
			}
			return true
		})
	}
	return violations, nil
}

func isForbidden(importPath string, rules []string) bool {
	for _, rule := range rules {
		if importPath == rule || strings.HasPrefix(importPath, rule+"/") {
			return true
		}
	}
	return false
}

const (
	cleanCore = `package demo

import "strings"

var _ = strings.TrimSpace
`
	cleanPresentation = `package presentation
`
)

func TestCheckTargets(t *testing.T) {
	t.Run("allowed imports", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "internal/features/demo/service.go", cleanCore)
		writeFixture(t, root, "internal/presentation/service.go", cleanPresentation)
		if err := Check(root); err != nil {
			t.Fatalf("allowed imports rejected: %v", err)
		}
	})
	t.Run("forbidden core import", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "internal/features/demo/service.go", "package demo\nimport \"os\"\nvar _ = os.ReadFile\n")
		writeFixture(t, root, "internal/presentation/service.go", cleanPresentation)
		err := Check(root)
		if err == nil || !strings.Contains(err.Error(), "forbidden import \"os\"") {
			t.Fatalf("forbidden import not reported: %v", err)
		}
	})
	t.Run("infra repository is not Core", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "internal/features/demo/service.go", cleanCore)
		writeFixture(t, root, "internal/features/demo/repository.go", "package demo\nimport \"os\"\nvar _ = os.ReadFile\n")
		writeFixture(t, root, "internal/presentation/service.go", cleanPresentation)
		if err := Check(root); err != nil {
			t.Fatalf("infra repository rejected as Core: %v", err)
		}
	})
	t.Run("zero targets", func(t *testing.T) {
		err := Check(t.TempDir())
		if err == nil || !strings.Contains(err.Error(), "no Core targets") {
			t.Fatalf("zero targets not reported: %v", err)
		}
	})
}

func TestForbiddenSurfaces(t *testing.T) {
	tests := []struct {
		name string
		file string
		body string
		want string
	}{
		{
			name: "core OS API",
			file: "internal/features/demo/service.go",
			body: "package demo\nimport \"os\"\nvar _ = os.ReadFile\n",
			want: "forbidden import \"os\"",
		},
		{
			name: "core stdout",
			file: "internal/features/demo/service.go",
			body: "package demo\nimport \"fmt\"\nfunc f() { fmt.Println(\"x\") }\n",
			want: "standard output fmt.Println",
		},
		{
			name: "core stdout dot import",
			file: "internal/features/demo/service.go",
			body: "package demo\nimport . \"fmt\"\nfunc f() { Println(\"x\") }\n",
			want: "standard output fmt.Println",
		},
		{
			name: "core alternate file name",
			file: "internal/features/demo/config.go",
			body: "package demo\nimport \"os\"\nvar _ = os.ReadFile\n",
			want: "forbidden import \"os\"",
		},
		{
			name: "core aliased import",
			file: "internal/features/demo/model.go",
			body: "package demo\nimport o \"os\"\nvar _ = o.ReadFile\n",
			want: "forbidden import \"os\"",
		},
		{
			name: "feature handler SQL",
			file: "internal/features/demo/handler.go",
			body: "package demo\nimport _ \"database/sql\"\n",
			want: "forbidden import \"database/sql\"",
		},
		{
			name: "presentation SQL",
			file: "internal/presentation/service.go",
			body: "package presentation\nimport _ \"database/sql\"\n",
			want: "forbidden import \"database/sql\"",
		},
		{
			name: "presentation process",
			file: "internal/presentation/service.go",
			body: "package presentation\nimport _ \"os/exec\"\n",
			want: "forbidden import \"os/exec\"",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			writeFixture(t, root, "internal/features/demo/service.go", cleanCore)
			writeFixture(t, root, "internal/presentation/service.go", cleanPresentation)
			writeFixture(t, root, tt.file, tt.body)
			err := Check(root)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("violation %q not reported: %v", tt.want, err)
			}
		})
	}
}

func writeFixture(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}
