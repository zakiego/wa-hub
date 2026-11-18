package schema_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/zakiego/wa-hub/internal/db"
)

// testdata/schema.golden.txt is sqlite_master of a database the Node code
// (src/shared/db.ts openDb) created, one JSON [type, name, sql] per line,
// ordered by type and name. It was generated once while the Node code
// existed and is not regenerated.
func TestSchemaMatchesNode(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "schema.golden.txt"))
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(t.Context(), db.FileConfig(filepath.Join(t.TempDir(), "inbox.db")), "vorneo", "vorneo")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	rows, err := d.All(t.Context(), "SELECT type, name, sql FROM sqlite_master ORDER BY type, name")
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	for _, r := range rows {
		// JSON.stringify leaves <, > and & as they are.
		enc := json.NewEncoder(&got)
		enc.SetEscapeHTML(false)
		if err := enc.Encode([]any{r["type"], r["name"], r["sql"]}); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(got.Bytes(), want) {
		gl := bytes.Split(got.Bytes(), []byte("\n"))
		wl := bytes.Split(want, []byte("\n"))
		for i := 0; i < max(len(gl), len(wl)); i++ {
			var g, w []byte
			if i < len(gl) {
				g = gl[i]
			}
			if i < len(wl) {
				w = wl[i]
			}
			if !bytes.Equal(g, w) {
				t.Fatalf("schema differs from Node at line %d:\n got: %s\nwant: %s", i+1, g, w)
			}
		}
	}
}
