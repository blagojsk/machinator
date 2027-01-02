package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/blagojsk/machinator/v2/internal/hub/store/storetest"
)

// TestARemovalSaysWhatItLeaves removes what an earlier release deployed, live previews included.
func TestARemovalSaysWhatItLeaves(t *testing.T) {
	db := earlierDSN(t)
	for _, args := range [][]string{
		{"app", "remove", "storefront-pr-7", "--project", "shop", "--env", "preview"},
		{"app", "remove", "storefront", "--project", "shop", "--env", "production"},
		{"env", "remove", "preview", "--project", "shop"},
		{"env", "remove", "production", "--project", "shop"},
		{"project", "remove", "shop"},
		{"project", "remove", "ledger"},
	} {
		code, stdout, stderr := runCLI(t, append(args, "--database-url", db)...)
		if code != exitOK || !strings.HasSuffix(stdout, "from the hub; its containers, DNS records and tunnels stay as they are\n") {
			t.Errorf("%v: exit %d, %q, %s; want it to say what stays", args, code, stdout, stderr)
		}
	}
	if code, stdout, stderr := runCLI(t, "project", "list", "--database-url", db); code != exitOK ||
		strings.Contains(stdout, "shop") || strings.Contains(stdout, "ledger") {
		t.Errorf("project list: exit %d, %q, %s; want no project left", code, stdout, stderr)
	}
}

// earlierDSN is a database whose default organization holds the rows of an earlier release, on web-1 and relay-1.
func earlierDSN(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	dsn := storetest.DSN(t)
	st, org := openOrgStore(t, dsn, "default")
	var ids []string
	for _, name := range []string{"web-1", "relay-1"} {
		host, _, err := org.AddHost(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, host.ID)
	}
	o, err := st.OrganizationByName(ctx, "default")
	if err != nil {
		t.Fatal(err)
	}
	storetest.EarlierReleaseAt(t, dsn, o.ID, ids[0], ids[1])
	return dsn
}
