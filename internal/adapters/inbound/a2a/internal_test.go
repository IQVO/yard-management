package a2a

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

func execCtx(parts ...*a2a.Part) *a2asrv.ExecutorContext {
	return &a2asrv.ExecutorContext{Message: a2a.NewMessage(a2a.MessageRoleUser, parts...)}
}

func TestParseSkillRequest(t *testing.T) {
	cases := []struct {
		name string
		ec   *a2asrv.ExecutorContext
		want string // "" = accepted; otherwise a fragment of the problem detail
	}{
		{"data part", execCtx(a2a.NewDataPart(map[string]any{"skill": "yard_status", "arguments": map[string]any{"siteId": "WH1"}})), ""},
		{"text part holding the JSON", execCtx(a2a.NewTextPart(`{"skill":"yard_status","arguments":{"siteId":"WH1"}}`)), ""},
		{"no message", &a2asrv.ExecutorContext{}, "no parts"},
		{"no parts", execCtx(), "no parts"},
		{"text that is not JSON", execCtx(a2a.NewTextPart("where is my trailer?")), "not valid"},
		{"trailing data", execCtx(a2a.NewTextPart(`{"skill":"yard_status"} {"skill":"x"}`)), "after the JSON document"},
		{"unknown top-level field", execCtx(a2a.NewDataPart(map[string]any{"skill": "yard_status", "args": 1})), "not valid"},
		{"no skill", execCtx(a2a.NewDataPart(map[string]any{"arguments": map[string]any{}})), `no "skill" field`},
		{"a url part", execCtx(a2a.NewFileURLPart("https://example.invalid/x", "text/plain")), "expected a data part"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, prob := parseSkillRequest(tc.ec)
			switch {
			case tc.want == "" && prob != nil:
				t.Fatalf("refused: %+v", prob)
			case tc.want != "" && prob == nil:
				t.Fatalf("accepted, want a problem containing %q", tc.want)
			case tc.want != "" && (!strings.Contains(prob.Detail, tc.want) || prob.Status != http.StatusBadRequest || !strings.HasSuffix(prob.Type, "/malformed-skill-request")):
				t.Fatalf("problem = %+v, want a 400 malformed-skill-request containing %q", prob, tc.want)
			}
		})
	}
}

// Absent arguments decode as {} so each skill's own required checks speak.
func TestDecodeStrictAbsentArgumentsAreAnEmptyObject(t *testing.T) {
	var args yardStatusArgs
	if err := decodeStrict(nil, &args); err != nil {
		t.Fatal(err)
	}
	if err := decodeStrict([]byte("  "), &args); err != nil {
		t.Fatal(err)
	}
	if err := decodeStrict([]byte(`[1]`), &args); err == nil {
		t.Fatal("an array is not an arguments object")
	}
}

// Infrastructure text never reaches an agent: an unrecognised error is a 500
// with an adapter-owned detail.
func TestProblemFromErrorWithholdsInfrastructureText(t *testing.T) {
	p := problemFromError(context.Background(), errors.New("boom: pq: password authentication failed for user yard"))
	if p.Status != http.StatusInternalServerError || !strings.HasSuffix(p.Type, "/internal-error") {
		t.Fatalf("problem = %+v", p)
	}
	for _, leak := range []string{"boom", "password", "pq"} {
		if strings.Contains(p.Detail, leak) || strings.Contains(p.Title, leak) {
			t.Fatalf("the problem leaks %q: %+v", leak, p)
		}
	}
}

// A typed domain error keeps its message and takes the REST status.
func TestProblemFromErrorKeepsTypedDomainErrors(t *testing.T) {
	p := problemFromError(context.Background(), shared.Invalid("reason must be one of ..."))
	if p.Status != http.StatusUnprocessableEntity || !strings.HasSuffix(p.Type, "/validation") || !strings.Contains(p.Detail, "reason must be") {
		t.Fatalf("problem = %+v", p)
	}
}

func TestSkillSummariesAreOneLine(t *testing.T) {
	for _, s := range []string{
		(&problem{Title: "t", Status: 400, Detail: "d"}).summary(),
	} {
		if strings.ContainsAny(s, "\r\n") {
			t.Fatalf("summary %q holds a line break", s)
		}
	}
}
