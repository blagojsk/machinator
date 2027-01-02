package store_test

import (
	"context"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

func TestMigration039(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	st := storetest.Open(t)
	insert := `INSERT INTO secrets_keys (purpose, generation, state, wrapped, created_at)
		VALUES ($1, $2, $3, $4, now())`
	live, none := []byte{1}, []byte(nil)

	if err := st.Exec(ctx, insert, "data", 1, "active", live); err != nil {
		t.Fatalf("the first active key: %v", err)
	}
	tests := []struct {
		name    string
		purpose string
		gen     int
		state   string
		wrapped []byte
		refused bool
	}{
		{"a second active key of one purpose", "data", 2, "active", live, true},
		{"an active key of another purpose", "recovery", 1, "active", live, false},
		{"a previous key", "data", 3, "previous", live, false},
		{"a second previous key of one purpose", "data", 4, "previous", live, true},
		{"a retired key with a wrapped value", "data", 5, "retired", live, true},
		{"a retired key with none", "data", 6, "retired", none, false},
		{"a live key with none", "data", 7, "retired", live, true},
		{"a previous key with none", "recovery", 2, "previous", none, true},
		{"a purpose that is neither", "other", 1, "active", live, true},
		{"the same generation again", "data", 1, "retired", none, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := st.Exec(ctx, insert, tt.purpose, tt.gen, tt.state, tt.wrapped)
			if tt.refused && err == nil {
				t.Error("the database accepted the row")
			}
			if !tt.refused && err != nil {
				t.Errorf("the database refused the row: %v", err)
			}
		})
	}

	t.Run("running the file again changes nothing", func(t *testing.T) {
		before, err := st.Count(ctx, `SELECT COUNT(*) FROM secrets_keys`)
		if err != nil {
			t.Fatal(err)
		}
		body, err := store.MigrationBody("039_secrets_keys.sql")
		if err != nil {
			t.Fatalf("MigrationBody: %v", err)
		}
		if err := st.Exec(ctx, body); err != nil {
			t.Fatalf("second run: %v", err)
		}
		if after, _ := st.Count(ctx, `SELECT COUNT(*) FROM secrets_keys`); after != before {
			t.Errorf("rows went from %d to %d", before, after)
		}
	})
}
