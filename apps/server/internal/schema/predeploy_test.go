package schema_test

import (
	"os"
	"strings"
	"testing"

	"github.com/zakiego/wa-hub/internal/schema"
)

// scripts/pre-deploy.sh counts migrations with grep -c '^\t{$' on schema.go
// (it runs before the build, so it can't ask Go). That count must stay equal
// to len(Migrations), or the script skips a snapshot a migration needs.
func TestMigrationLinesForPreDeploy(t *testing.T) {
	b, err := os.ReadFile("schema.go")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if line == "\t{" {
			n++
		}
	}
	if n != len(schema.Migrations) {
		t.Fatalf("schema.go has %d lines that are a lone tab and {, but %d migrations: keep one such line per migration and no others", n, len(schema.Migrations))
	}
}
