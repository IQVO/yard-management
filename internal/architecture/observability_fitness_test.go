package architecture

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Observability standard v2 (ADR 0024): every binary logs through
// telemetry.WithTraceContext, and every pgxpool is opened by
// pgtrace.Instrument, which traces it without quoting values.
var (
	jsonHandler = regexp.MustCompile(`slog\.NewJSONHandler\(`)
	wrapped     = regexp.MustCompile(`telemetry\.WithTraceContext\(slog\.NewJSONHandler\(`)
	rawPool     = regexp.MustCompile(`pgxpool\.New(WithConfig)?\(`)
)

func unwrappedLoggers(src string) int {
	return len(jsonHandler.FindAllString(src, -1)) - len(wrapped.FindAllString(src, -1))
}

func TestLoggersCarryTraceContextAndPoolsAreTraced(t *testing.T) {
	for _, root := range []string{"../../cmd", "../../internal"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if unwrappedLoggers(string(b)) > 0 {
				t.Errorf("%s: WHAT: slog JSON handler without trace ids. WHY: log lines cannot be joined to traces. FIX: wrap it in telemetry.WithTraceContext(...)", path)
			}
			if rawPool.Match(b) && !strings.Contains(filepath.ToSlash(path), "outbound/pgtrace/") && !strings.Contains(filepath.ToSlash(path), "internal/testing/") {
				t.Errorf("%s: WHAT: pgxpool opened directly. WHY: its queries are invisible in traces. FIX: open it with pgtrace.Instrument", path)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestObservabilityDetectorsFailOnBadFixtures(t *testing.T) {
	if unwrappedLoggers(`slog.New(slog.NewJSONHandler(os.Stdout, nil))`) == 0 {
		t.Error("an unwrapped handler passed")
	}
	if !rawPool.MatchString(`pgxpool.NewWithConfig(ctx, cfg)`) || !rawPool.MatchString(`pgxpool.New(ctx, url)`) {
		t.Error("an untraced pool passed")
	}
}
