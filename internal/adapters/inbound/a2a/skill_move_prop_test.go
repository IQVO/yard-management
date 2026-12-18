package a2a

import (
	"encoding/json"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// TestRequireNamesEveryMissingArgumentProp: require() is nil exactly when the trailer id, the
// destination kind and the destination code are all non-blank, and otherwise names each missing one.
func TestRequireNamesEveryMissingArgumentProp(t *testing.T) {
	values := []string{"", " ", "\t\n", "x"}
	rapid.Check(t, func(rt *rapid.T) {
		a := requestMoveArgs{TrailerID: rapid.SampledFrom(values).Draw(rt, "trailer")}
		if rapid.Bool().Draw(rt, "hasTo") {
			a.To = &destinationArgs{Kind: rapid.SampledFrom(values).Draw(rt, "kind"), Code: rapid.SampledFrom(values).Draw(rt, "code")}
		}
		prob := a.require()
		wantTrailer := blank(a.TrailerID)
		wantKind := a.To == nil || blank(a.To.Kind)
		wantCode := a.To == nil || blank(a.To.Code)
		if !wantTrailer && !wantKind && !wantCode {
			if prob != nil {
				rt.Fatalf("complete arguments refused: %+v", prob)
			}
			return
		}
		if prob == nil || prob.Status != 400 {
			rt.Fatalf("incomplete arguments %+v answered %+v", a, prob)
		}
		for name, missing := range map[string]bool{"trailerId": wantTrailer, "to.kind": wantKind, "to.code": wantCode} {
			if strings.Contains(prob.Detail, name) != missing {
				rt.Fatalf("detail %q: mention of %s should be %v", prob.Detail, name, missing)
			}
		}
	})
}

// FuzzRequestMoveArgs: any bytes as the arguments of request_yard_move never panic; a document
// that passes the strict decode and require() names a trailer, a destination kind and a code;
// otherwise the answer is a 400 problem.
func FuzzRequestMoveArgs(f *testing.F) {
	for _, s := range []string{
		``, `{}`, `null`, `{"idempotencyKey":"k","trailerId":"trl-1","to":{"kind":"DOOR","code":"WH1-D1"}}`,
		`{"to":null}`, `{"trailerId":"t","to":{"kind":"DOOR","code":" "}}`, `{"trailerId":"t","to":{"kind":"","code":"C"}}`, `{"trailerId":" ","to":{"kind":"SPOT","code":"C"}}`, `{"to":{"kind":" ","code":""}}`, `{"trailerId":"t","unknown":1}`, `{"priorityBand":"x"}`, `{"to":{"kind":"SPOT","code":"P"}} {}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		var args requestMoveArgs
		if prob := decodeArgs(raw, &args); prob != nil {
			if prob.Status != 400 {
				t.Fatalf("decodeArgs refused %q with status %d, want 400", raw, prob.Status)
			}
			return
		}
		prob := args.require()
		if prob == nil {
			if blank(args.TrailerID) || args.To == nil || blank(args.To.Kind) || blank(args.To.Code) {
				t.Fatalf("require() accepted %+v", args)
			}
			return
		}
		if prob.Status != 400 {
			t.Fatalf("require() answered status %d, want 400", prob.Status)
		}
		missing := args.To == nil || blank(args.To.Kind) || blank(args.To.Code) || blank(args.TrailerID)
		if !missing {
			t.Fatalf("require() refused complete arguments %+v: %s", args, prob.Detail)
		}
	})
}

// TestFingerprintIgnoresAttributionProp: the fingerprint of request_yard_move is a function of the
// business arguments only: not of the key or the attribution, but of every other argument.
func TestFingerprintIgnoresAttributionProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		a := requestMoveArgs{
			TrailerID: rapid.String().Draw(rt, "trailer"), To: &destinationArgs{Kind: rapid.String().Draw(rt, "kind"), Code: rapid.String().Draw(rt, "code")},
			Reason: rapid.String().Draw(rt, "reason"), PriorityBand: rapid.IntRange(0, 9).Draw(rt, "band"), DueBy: rapid.String().Draw(rt, "due"),
		}
		base, err := fingerprint(skillRequestYardMove, a, callArgKeys)
		if err != nil {
			rt.Fatal(err)
		}
		b := a
		b.IdempotencyKey, b.ProposalID, b.ApprovedBy, b.AgentID = rapid.String().Draw(rt, "k"), rapid.String().Draw(rt, "p"), rapid.String().Draw(rt, "a"), rapid.String().Draw(rt, "g")
		if got, _ := fingerprint(skillRequestYardMove, b, callArgKeys); got != base {
			rt.Fatal("the key or the attribution changed the fingerprint")
		}
		mutations := map[string]func(requestMoveArgs) requestMoveArgs{
			"trailer": func(x requestMoveArgs) requestMoveArgs { x.TrailerID += "x"; return x },
			"reason":  func(x requestMoveArgs) requestMoveArgs { x.Reason += "x"; return x },
			"band":    func(x requestMoveArgs) requestMoveArgs { x.PriorityBand += 10; return x },
			"dueBy":   func(x requestMoveArgs) requestMoveArgs { x.DueBy += "x"; return x },
			"kind":    func(x requestMoveArgs) requestMoveArgs { to := *x.To; to.Kind += "x"; x.To = &to; return x },
			"code":    func(x requestMoveArgs) requestMoveArgs { to := *x.To; to.Code += "x"; x.To = &to; return x },
		}
		for name, mutate := range mutations {
			if got, _ := fingerprint(skillRequestYardMove, mutate(a), callArgKeys); got == base {
				rt.Fatalf("changing %s kept the fingerprint", name)
			}
		}
		if got, _ := fingerprint("other_skill", a, callArgKeys); got == base {
			rt.Fatal("a different skill kept the fingerprint")
		}
		if _, err := json.Marshal(a); err != nil || strings.TrimSpace(base) == "" {
			rt.Fatal("empty fingerprint")
		}
	})
}
