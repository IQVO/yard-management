package a2a

// The replay class and status of each A2A problem (ADR 0019) are the REST
// adapter's for the same slug. This test reads the REST catalogue's source (the
// adapters never import each other), so a class or status changed on one side
// and not the other fails here. It is the twin of the MCP adapter's test.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"strconv"
	"testing"
)

const restErrorsPath = "../http/errors.go"

// a2aOnly are the entries with no REST catalogue entry: the guard's own and the
// request-shape problems of this adapter.
var a2aOnly = map[string]bool{
	"idempotency-key-required": true, "idempotency-key-invalid": true, "idempotency-key-reused": true,
	"invalid-argument": true, "malformed-skill-request": true, "unknown-skill": true, "internal-error": true,
}

type restEntry struct {
	class  string
	status int
}

// restCatalogue reads slug -> (class identifier, status) off the REST
// `problemCatalogue` literal.
func restCatalogue(t *testing.T) map[string]restEntry {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), restErrorsPath, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatalf("parse %s: %v", restErrorsPath, err)
	}
	out := map[string]restEntry{}
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || len(spec.Names) != 1 || spec.Names[0].Name != "problemCatalogue" || len(spec.Values) != 1 {
			return true
		}
		for _, elt := range spec.Values[0].(*ast.CompositeLit).Elts {
			parts := elt.(*ast.CompositeLit).Elts
			if len(parts) != 3 {
				t.Fatalf("a REST catalogue entry has %d parts, want 3 (error, problem, class)", len(parts))
			}
			slug, status := slugAndStatus(t, parts[1])
			out[slug] = restEntry{class: parts[2].(*ast.Ident).Name, status: status}
		}
		return false
	})
	if len(out) == 0 {
		t.Fatal("no entry found in the REST problemCatalogue: teach this test the new shape")
	}
	return out
}

// slugAndStatus reads `conflict("slug", "title")` (and its siblings) or
// `problem{http.StatusX, "slug", "title"}`.
func slugAndStatus(t *testing.T, e ast.Expr) (string, int) {
	t.Helper()
	var lit ast.Expr
	status := 0
	switch p := e.(type) {
	case *ast.CallExpr:
		lit = p.Args[0]
		switch p.Fun.(*ast.Ident).Name {
		case "conflict":
			status = http.StatusConflict
		case "unprocessable":
			status = http.StatusUnprocessableEntity
		case "notFound":
			status = http.StatusNotFound
		case "badRequest":
			status = http.StatusBadRequest
		}
	case *ast.CompositeLit:
		lit = p.Elts[1]
		if sel, ok := p.Elts[0].(*ast.SelectorExpr); ok {
			status = statusByName[sel.Sel.Name]
		}
	default:
		t.Fatalf("a REST problem this test cannot read: %T", e)
	}
	slug, err := strconv.Unquote(lit.(*ast.BasicLit).Value)
	if err != nil {
		t.Fatal(err)
	}
	return slug, status
}

var statusByName = map[string]int{
	"StatusBadRequest": http.StatusBadRequest, "StatusNotFound": http.StatusNotFound, "StatusConflict": http.StatusConflict,
	"StatusUnprocessableEntity": http.StatusUnprocessableEntity, "StatusPreconditionFailed": http.StatusPreconditionFailed,
}

func className(c replayClass) string {
	switch c {
	case replayFinal:
		return "replayFinal"
	case replayRetryable:
		return "replayRetryable"
	}
	return "unset"
}

func TestEveryA2AProblemDeclaresTheClassAndStatusOfItsRESTTwin(t *testing.T) {
	rest := restCatalogue(t)
	for _, e := range errorCatalogue {
		if e.replay == replayUnset {
			t.Errorf("%s has no replay class: declare replayFinal or replayRetryable on its entry (ADR 0019)", e.slug)
			continue
		}
		twin, ok := rest[e.slug]
		switch {
		case !ok && !a2aOnly[e.slug]:
			t.Errorf("%s has no entry in the REST catalogue: add one, or list it in a2aOnly", e.slug)
		case ok && className(e.replay) != twin.class:
			t.Errorf("%s is %s here and %s in the REST catalogue: one class per problem type on every surface", e.slug, className(e.replay), twin.class)
		case ok && twin.status != 0 && e.status != twin.status:
			t.Errorf("%s answers %d here and %d in the REST catalogue", e.slug, e.status, twin.status)
		}
	}
}
