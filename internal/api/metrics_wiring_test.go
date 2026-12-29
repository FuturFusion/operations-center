package api_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	modulePath = "github.com/FuturFusion/operations-center"

	daemonPackage = modulePath + "/internal/api"

	acmeConstructor = modulePath + "/internal/system/adapter/middleware.NewACMEPortWithMetrics"
)

var (
	metricsConstructorRegexp = regexp.MustCompile(`^New\w+WithMetrics$`)
	clientConstructorRegexp  = regexp.MustCompile(`\.New\w*Client(Port)?WithMetrics$`)

	// The Raft repositories in the cluster package are not decorated.
	repoConstructorRegexp = regexp.MustCompile(`/internal/(image|inventory|provisioning|system|warning)/repo/sqlite\.New\w+$`)
)

// constructorCall is a call of a function of another package. Both names are qualified by the import path.
type constructorCall struct {
	// caller is the import path of the calling package.
	caller string
	name   string
	// args are the names of the functions called directly in the arguments.
	args []string
}

func TestMetricsDecoratorsWired(t *testing.T) {
	t.Parallel()

	// Setup
	wantCalls := map[string]int{}

	// Run test
	defined, calls := parseConstructors(t, metricsConstructorRegexp)

	// Assert
	for _, constructor := range defined {
		wantCalls[constructor] = 1
	}

	// The membership service and the system service have their own ACME port.
	wantCalls[acmeConstructor] = 2

	require.NotEmpty(t, defined, "the code base contains generated metrics decorators")
	require.Equal(t, wantCalls, countMetricsCalls(calls), "wire each decorator once in the daemon or exclude its interface in .mockery-metrics.yaml, otherwise its component exposes no or wrong metrics")
	require.Empty(t, clientsWithoutErrorWrapper(calls), "nest the constructor of the error wrapper directly in the metrics decorator of a client, otherwise the retryable label is wrong")
	require.Empty(t, wrongErrorWrappers(calls), "use the error wrapper function of the client, otherwise the retryable label is wrong")
	require.Empty(t, undecoratedRepos(calls), "nest the constructor of each repository directly in its metrics decorator, otherwise its calls are not counted")
}

func countMetricsCalls(calls []constructorCall) map[string]int {
	counts := map[string]int{}
	for _, call := range calls {
		if isMetricsConstructor(call.name) {
			counts[call.name]++
		}
	}

	return counts
}

func clientsWithoutErrorWrapper(calls []constructorCall) []string {
	var clients []string
	for _, call := range calls {
		if !clientConstructorRegexp.MatchString(call.name) {
			continue
		}

		want := strings.TrimSuffix(call.name, "WithMetrics") + "WithErrorWrapper"
		if len(call.args) != 1 || call.args[0] != want {
			clients = append(clients, call.name)
		}
	}

	return clients
}

// wrongErrorWrappers returns the error wrappers that the daemon uses with an unexpected wrapper function.
func wrongErrorWrappers(calls []constructorCall) []string {
	var wrappers []string
	for _, call := range calls {
		if call.caller != daemonPackage || !strings.HasSuffix(call.name, "WithErrorWrapper") {
			continue
		}

		want := modulePath + "/internal/domain.RetryableWrapper"
		if strings.HasSuffix(call.name, ".NewBMCServerClientPortWithErrorWrapper") {
			want = modulePath + "/internal/provisioning/adapter/bmc/redfish.ErrorWrapper"
		}

		if len(call.args) == 0 || call.args[len(call.args)-1] != want {
			wrappers = append(wrappers, call.name)
		}
	}

	return wrappers
}

// undecoratedRepos returns the repositories that the daemon uses without a metrics decorator.
func undecoratedRepos(calls []constructorCall) []string {
	undecorated := map[string]int{}
	for _, call := range calls {
		if call.caller != daemonPackage {
			continue
		}

		if repoConstructorRegexp.MatchString(call.name) {
			undecorated[call.name]++
		}

		if !isMetricsConstructor(call.name) {
			continue
		}

		for _, arg := range call.args {
			undecorated[arg]--
		}
	}

	var repos []string
	for name, count := range undecorated {
		if count > 0 {
			repos = append(repos, name)
		}
	}

	return repos
}

func isMetricsConstructor(name string) bool {
	return metricsConstructorRegexp.MatchString(name[strings.LastIndex(name, ".")+1:])
}

// parseConstructors returns the constructors matching constructorRegexp and the calls of functions of other packages in the non-test code.
func parseConstructors(t *testing.T, constructorRegexp *regexp.Regexp) (defined []string, calls []constructorCall) {
	t.Helper()

	root := filepath.Join("..", "..")
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}

			if d.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}

			file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}

			relDir, err := filepath.Rel(root, filepath.Dir(name))
			if err != nil {
				return err
			}

			pkg := path.Join(modulePath, filepath.ToSlash(relDir))
			for _, constructor := range declaredConstructors(file, constructorRegexp) {
				defined = append(defined, pkg+"."+constructor)
			}

			calls = append(calls, constructorCalls(pkg, file)...)

			return nil
		})
		require.NoError(t, err)
	}

	return defined, calls
}

// declaredConstructors returns the functions declared in file whose name matches constructorRegexp.
func declaredConstructors(file *ast.File, constructorRegexp *regexp.Regexp) []string {
	var constructors []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && constructorRegexp.MatchString(fn.Name.Name) {
			constructors = append(constructors, fn.Name.Name)
		}
	}

	return constructors
}

func constructorCalls(caller string, file *ast.File) []constructorCall {
	imports := importPaths(file)

	var calls []constructorCall
	ast.Inspect(file, func(node ast.Node) bool {
		expr, ok := node.(ast.Expr)
		if !ok {
			return true
		}

		name, ok := calledFunction(imports, expr)
		if !ok {
			return true
		}

		var args []string
		for _, arg := range expr.(*ast.CallExpr).Args {
			argName, ok := calledFunction(imports, arg)
			if ok {
				args = append(args, argName)
			}
		}

		calls = append(calls, constructorCall{caller: caller, name: name, args: args})

		return true
	})

	return calls
}

func importPaths(file *ast.File) map[string]string {
	imports := map[string]string{}
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}

		name := path.Base(importPath)
		if spec.Name != nil {
			name = spec.Name.Name
		}

		imports[name] = importPath
	}

	return imports
}

// calledFunction returns the qualified name of the function if expr calls a function of an imported package.
func calledFunction(imports map[string]string, expr ast.Expr) (string, bool) {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return "", false
	}

	selector, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}

	pkg, ok := selector.X.(*ast.Ident)
	if !ok {
		return "", false
	}

	importPath, ok := imports[pkg.Name]

	return importPath + "." + selector.Sel.Name, ok
}
