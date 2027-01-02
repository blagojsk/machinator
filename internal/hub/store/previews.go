package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ErrNameTaken is the refusal of a name that is already held where it has to be unique.
var ErrNameTaken = errors.New("the name is taken")

// nameTakenError carries the sentence a write answers with and matches ErrNameTaken.
type nameTakenError struct{ msg string }

func (e nameTakenError) Error() string        { return e.msg }
func (e nameTakenError) Is(target error) bool { return target == ErrNameTaken }

// nameTaken replaces err with sentence when err is a unique constraint on a name refusing the write. Such a
// constraint is named <table>_<columns>_name_key, or _slug_key; a collision on any other is not the caller's.
func nameTaken(err error, sentence string, name string) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" &&
		(strings.HasSuffix(pg.ConstraintName, "_name_key") || strings.HasSuffix(pg.ConstraintName, "_slug_key")) {
		return nameTakenError{msg: fmt.Sprintf(sentence, name)}
	}
	return err
}

// deletePreviewsUnder deletes what a removal of applications would leave a preview pointing at: every preview of one
// of them or held by one of them, and the applications that held a preview of one of them, which may be in another
// environment, with their tags and variables. column is a column of applications, a literal of the callers, and the
// applications are those that hold id in it.
func deletePreviewsUnder(ctx context.Context, tx pgx.Tx, orgID, column, id string) error {
	under := `(SELECT id FROM applications WHERE org_id = $1 AND ` + column + ` = $2)`
	rows, err := tx.Query(ctx, `SELECT application_id FROM previews
		WHERE org_id = $1 AND application_id IS NOT NULL AND base_application_id IN `+under, orgID, id)
	if err != nil {
		return err
	}
	held, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM previews WHERE org_id = $1
		AND (base_application_id IN `+under+` OR application_id IN `+under+`)`, orgID, id); err != nil {
		return err
	}
	for _, q := range []string{
		`DELETE FROM tags WHERE org_id = $1 AND kind = 'application' AND target_id = ANY ($2)`,
		`DELETE FROM variables WHERE org_id = $1 AND scope = 'application' AND scope_id = ANY ($2)`,
		`DELETE FROM applications WHERE org_id = $1 AND id = ANY ($2)`,
	} {
		if _, err := tx.Exec(ctx, q, orgID, held); err != nil {
			return err
		}
	}
	return nil
}
