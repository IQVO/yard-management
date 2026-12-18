package shared_test

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/claudioed/yard-management/internal/domain/shared"
)

func pbtISOBody(t *rapid.T) string {
	letters := rapid.StringOfN(rapid.RuneFrom([]rune("ABCDEFGHIJKLMNOPQRSTUVWXYZ")), 3, 3, -1).Draw(t, "owner")
	cat := rapid.SampledFrom([]string{"U", "J", "Z"}).Draw(t, "category")
	serial := rapid.StringOfN(rapid.RuneFrom([]rune("0123456789")), 6, 6, -1).Draw(t, "serial")
	return letters + cat + serial
}

// TestISO6346CheckDigitProp: a body with its computed check digit is an accepted container number
// (and keeps the ISO6346 scheme); any other final digit is refused with ErrInvalidUnitNumber; a
// body without the check digit is refused naming it.
func TestISO6346CheckDigitProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		body := pbtISOBody(rt)
		digit, ok := shared.ISO6346CheckDigit(body)
		if !ok || digit < 0 || digit > 9 {
			rt.Fatalf("ISO6346CheckDigit(%q) = %d, %v", body, digit, ok)
		}
		good := body + strconv.Itoa(digit)
		u, err := shared.NewUnitNumber(good, shared.KindContainer, "")
		if err != nil || u.String() != good || u.Scheme() != shared.SchemeISO6346 {
			rt.Fatalf("NewUnitNumber(%q) = %v, %v", good, u, err)
		}
		wrong := (digit + rapid.IntRange(1, 9).Draw(rt, "shift")) % 10
		if _, err := shared.NewUnitNumber(body+strconv.Itoa(wrong), shared.KindContainer, ""); !errors.Is(err, shared.ErrInvalidUnitNumber) {
			rt.Fatalf("%s%d accepted, err %v", body, wrong, err)
		}
		if _, err := shared.NewUnitNumber(body, shared.KindContainer, ""); !errors.Is(err, shared.ErrInvalidUnitNumber) || !strings.Contains(err.Error(), strconv.Itoa(digit)) {
			rt.Fatalf("a body without its check digit: %v", err)
		}
		// The declared scheme makes any kind check the same rule.
		if _, err := shared.NewUnitNumber(good, shared.KindDryVan, shared.SchemeISO6346); err != nil {
			rt.Fatalf("declared ISO6346 on a dry van: %v", err)
		}
	})
}

// TestFreeFormUnitNumberProp: a non-container unit keeps any non-blank, NUL-free text of at most
// 64 characters exactly as given, with no scheme.
func TestFreeFormUnitNumberProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		s := rapid.StringN(0, 80, -1).Draw(rt, "number")
		kind := rapid.SampledFrom([]shared.TrailerKind{shared.KindDryVan, shared.KindReefer, shared.KindFlatbed}).Draw(rt, "kind")
		u, err := shared.NewUnitNumber(s, kind, "")
		valid := !shared.IsBlank(s) && !strings.ContainsRune(s, 0) && len([]rune(s)) <= 64
		if (err == nil) != valid {
			rt.Fatalf("NewUnitNumber(%q): err %v, want accepted=%v", s, err, valid)
		}
		if err == nil && (u.String() != s || u.Scheme() != "") {
			rt.Fatalf("NewUnitNumber(%q) = %q / %q", s, u.String(), u.Scheme())
		}
	})
}

// TestSealClassOrderProp: Satisfies is the I < S < H order: reflexive, transitive, no minimum is
// always met, an absent class never meets a minimum, and RequireSealClass agrees with it.
func TestSealClassOrderProp(t *testing.T) {
	classes := []shared.SealClass{"", shared.SealClassIndicative, shared.SealClassSecurity, shared.SealClassHighSecurity}
	rank := map[shared.SealClass]int{"": 0, shared.SealClassIndicative: 1, shared.SealClassSecurity: 2, shared.SealClassHighSecurity: 3}
	rapid.Check(t, func(rt *rapid.T) {
		a := rapid.SampledFrom(classes).Draw(rt, "a")
		b := rapid.SampledFrom(classes).Draw(rt, "b")
		c := rapid.SampledFrom(classes).Draw(rt, "c")
		want := b == "" || (a != "" && rank[a] >= rank[b])
		if a.Satisfies(b) != want {
			rt.Fatalf("%q.Satisfies(%q) = %v, want %v", a, b, a.Satisfies(b), want)
		}
		if a != "" && !a.Satisfies(a) {
			rt.Fatalf("%q does not satisfy itself", a)
		}
		if a.Satisfies(b) && b.Satisfies(c) && b != "" && !a.Satisfies(c) {
			rt.Fatalf("not transitive: %q >= %q >= %q", a, b, c)
		}
		if err := shared.RequireSealClass(a, b); (err == nil) != a.Satisfies(b) || (err != nil && !errors.Is(err, shared.ErrSealClassTooLow)) {
			rt.Fatalf("RequireSealClass(%q, %q) = %v", a, b, err)
		}
	})
}

// TestParsersAcceptOnlyWhatTheyDefineProp: every parser either refuses with its sentinel error or
// returns a value that is valid and equal to the input text (no normalisation), for any string.
func TestParsersAcceptOnlyWhatTheyDefineProp(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		s := rapid.OneOf(rapid.String(), rapid.SampledFrom([]string{"", "1", "1.4", "1.4S", " 3", "UN1203", "un1203", "UN12034", "UN12A4", "I", "S", "H", "h"})).Draw(rt, "s")
		pbtCheckSealClass(rt, s)
		pbtCheckHazmat(rt, s)
		pbtCheckUN(rt, s)
		k := shared.ParseSpotKind(s)
		if k.Known() != (string(k) == s && s != "") && k != shared.SpotKindUnknown {
			rt.Fatalf("ParseSpotKind(%q) = %q", s, k)
		}
		if shared.ParseSpotKind(string(k)) != k {
			rt.Fatalf("ParseSpotKind is not idempotent on %q", k)
		}
	})
}

func pbtCheckSealClass(rt *rapid.T, s string) {
	c, err := shared.ParseSealClass(s)
	if err != nil {
		if !errors.Is(err, shared.ErrInvalidSealClass) {
			rt.Fatalf("ParseSealClass(%q): %v", s, err)
		}
		return
	}
	if string(c) != s || (s != "" && !c.Valid()) {
		rt.Fatalf("ParseSealClass(%q) = %q", s, c)
	}
}

func pbtCheckHazmat(rt *rapid.T, s string) {
	c, err := shared.ParseHazmatClass(s)
	if err != nil {
		if !errors.Is(err, shared.ErrInvalidHazmatClass) {
			rt.Fatalf("ParseHazmatClass(%q): %v", s, err)
		}
		return
	}
	if string(c) != s || (s != "" && !c.Valid()) {
		rt.Fatalf("ParseHazmatClass(%q) = %q", s, c)
	}
}

func pbtCheckUN(rt *rapid.T, s string) {
	n, err := shared.ParseUNNumber(s)
	if err != nil {
		if !errors.Is(err, shared.ErrInvalidUNNumber) {
			rt.Fatalf("ParseUNNumber(%q): %v", s, err)
		}
		return
	}
	if string(n) != s || (s != "" && (len(s) != 6 || s[:2] != "UN")) {
		rt.Fatalf("ParseUNNumber(%q) = %q", s, n)
	}
}

// FuzzNewUnitNumber: never panics; an accepted number is returned as given and an accepted
// container number carries the ISO 6346 scheme and a correct check digit.
func FuzzNewUnitNumber(f *testing.F) {
	for _, s := range []string{"", "TR-1042", "MSKU6395562", "MSKU639556", "msku6395562", "ABCU123456\x00"} {
		f.Add(s, uint8(3), "")
		f.Add(s, uint8(0), "ISO6346")
	}
	f.Fuzz(func(t *testing.T, s string, kindIdx uint8, scheme string) {
		kind := shared.TrailerKinds[int(kindIdx)%len(shared.TrailerKinds)]
		u, err := shared.NewUnitNumber(s, kind, shared.UnitScheme(scheme))
		if err != nil {
			return
		}
		if u.String() != s || shared.IsBlank(s) || strings.ContainsRune(s, 0) {
			t.Fatalf("accepted %q as %q", s, u.String())
		}
		if u.Scheme() == shared.SchemeISO6346 {
			d, ok := shared.ISO6346CheckDigit(s[:10])
			if !ok || len(s) != 11 || s[10:] != strconv.Itoa(d) {
				t.Fatalf("accepted %q as ISO 6346 with a wrong check digit (want %d)", s, d)
			}
		}
	})
}

// FuzzValidateSCAC: accepted codes are empty or 2..4 upper-case ASCII letters.
func FuzzValidateSCAC(f *testing.F) {
	for _, s := range []string{"", "ACME", "A", "ABCDE", "ac", "AÉ", "A1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if err := shared.ValidateSCAC(s); err != nil {
			if !errors.Is(err, shared.ErrInvalidCarrier) {
				t.Fatalf("ValidateSCAC(%q): %v", s, err)
			}
			return
		}
		if s == "" {
			return
		}
		if len(s) < 2 || len(s) > 4 || strings.Trim(s, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" {
			t.Fatalf("ValidateSCAC accepted %q", s)
		}
	})
}
