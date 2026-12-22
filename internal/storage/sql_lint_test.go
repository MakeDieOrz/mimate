package storage

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// TestNoUntypedParamIntervalArithmetic prevents PostgreSQL SQLSTATE 42883
// ("operator does not exist: timestamp with time zone >= interval") caused by
// pgx inferring untyped $N parameters as interval inside `$N - INTERVAL '...'`.
func TestNoUntypedParamIntervalArithmetic(t *testing.T) {
	badRE := regexp.MustCompile(`\$\d+\s*[-+]\s*INTERVAL`)
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob storage files: %v", err)
	}
	for _, f := range files {
		if f == "sql_lint_test.go" {
			continue
		}
		raw, rerr := os.ReadFile(f)
		if rerr != nil {
			t.Fatalf("read %s: %v", f, rerr)
		}
		if loc := badRE.Find(raw); loc != nil {
			t.Fatalf("%s contains untyped parameter interval arithmetic %q; compute bounds in Go instead", f, string(loc))
		}
	}
}
