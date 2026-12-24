// Package archtest fails the build when a package imports something its
// layer is not allowed to know about. The dependency rule is:
//
//	domain  <-  usecase  <-  adapter  <-  cmd
package archtest

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/dylan-jung/server-storage"

func isStdlib(imp string) bool {
	first, _, _ := strings.Cut(imp, "/")
	return !strings.Contains(first, ".")
}

// allowed reports whether a package (path relative to the module root) may
// import imp.
func allowed(pkg, imp string) bool {
	if isStdlib(imp) {
		// The inner layers decide; they do not talk to networks, databases,
		// the file system or the process. Those belong to adapters.
		if pkg == "internal/domain" || strings.HasPrefix(pkg, "internal/usecase") {
			for _, io := range []string{"net", "database", "os", "html", "embed", "log", "syscall"} {
				if imp == io || strings.HasPrefix(imp, io+"/") {
					return false
				}
			}
		}
		return true
	}
	internal := strings.TrimPrefix(imp, module+"/")
	ours := internal != imp
	switch {
	case pkg == "internal/domain":
		// Pure rules. Unicode normalization is the one outside helper.
		return imp == "golang.org/x/text/unicode/norm"
	case strings.HasPrefix(pkg, "internal/usecase"):
		return internal == "internal/domain" || internal == "internal/usecase/port"
	case strings.HasPrefix(pkg, "internal/infra/"):
		return false
	case strings.HasPrefix(pkg, "internal/adapter/"):
		if !ours {
			return true // drivers and SDKs live here
		}
		if internal == "internal/domain" || strings.HasPrefix(internal, "internal/usecase") {
			return true
		}
		// An adapter may use its own family (blob drivers share blobtest),
		// never another adapter.
		family := func(p string) string {
			parts := strings.Split(p, "/")
			if len(parts) < 3 {
				return p
			}
			return parts[2]
		}
		return strings.HasPrefix(internal, "internal/adapter/") && family(internal) == family(pkg)
	}
	return true // cmd and web wire things together
}

func TestDependencyRule(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	checked := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "legacy", ".git", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, filepath.Dir(p))
		pkg := filepath.ToSlash(rel)
		for _, spec := range file.Imports {
			imp, _ := strconv.Unquote(spec.Path.Value)
			checked++
			if !allowed(pkg, imp) {
				t.Errorf("%s: package %s must not import %s", filepath.ToSlash(p), pkg, imp)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked < 50 {
		t.Fatalf("only %d imports checked; is the test looking at the right directory?", checked)
	}
}

func TestRuleItself(t *testing.T) {
	cases := []struct {
		pkg, imp string
		want     bool
	}{
		{"internal/domain", "strings", true},
		{"internal/domain", module + "/internal/usecase", false},
		{"internal/domain", "database/sql", false},
		{"internal/usecase", "net/http", false},
		{"internal/usecase", "os", false},
		{"internal/usecase", "io", true},
		{"internal/adapter/sqlite", "database/sql", true},
		{"internal/usecase", module + "/internal/domain", true},
		{"internal/usecase", module + "/internal/adapter/sqlite", false},
		{"internal/usecase", "gocloud.dev/blob", false},
		{"internal/usecase/port", module + "/internal/adapter/httpapi", false},
		{"internal/adapter/httpapi", module + "/internal/usecase", true},
		{"internal/adapter/httpapi", module + "/internal/adapter/sqlite", false},
		{"internal/adapter/blob/local", module + "/internal/adapter/blob/blobtest", true},
		{"internal/adapter/sqlite", "modernc.org/sqlite", true},
		{"internal/infra/config", module + "/internal/domain", false},
		{"cmd/server", module + "/internal/adapter/sqlite", true},
	}
	for _, c := range cases {
		if got := allowed(c.pkg, c.imp); got != c.want {
			t.Errorf("allowed(%s, %s) = %v", c.pkg, c.imp, got)
		}
	}
}
