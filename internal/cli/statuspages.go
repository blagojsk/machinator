package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/blagojsk/machinator/v2/internal/hub/store"
	"github.com/blagojsk/machinator/v2/internal/model"
)

// runStatusPage routes `machinator status-page`. See runHost for how it
// answers -h, --help, help and a bare `status-page`.
func runStatusPage(ctx context.Context, e env, args []string) error {
	if len(args) == 0 {
		printStatusPageUsage(e.stderr)
		return &usageError{}
	}
	switch args[0] {
	case "-h", "--help", "help":
		printStatusPageUsage(e.stdout)
		return nil
	case "add":
		return runStatusPageAdd(ctx, e, args[1:])
	case "list":
		return runStatusPageList(ctx, e, args[1:])
	case "remove":
		return runStatusPageRemove(ctx, e, args[1:])
	}
	return usagef(func() { printStatusPageUsage(e.stderr) }, "%q is not a status-page subcommand", args[0])
}

// printStatusPageUsage writes status-page's own usage. See printHostUsage.
func printStatusPageUsage(w io.Writer) {
	fmt.Fprintf(w, "Usage: %s status-page <add|list|remove> ...\n", Program)
	fmt.Fprintf(w, "  %s status-page add --slug S --title T --org ORG [--description D] [--checks 1,2]\n", Program)
	fmt.Fprintf(w, "  %s status-page list\n", Program)
	fmt.Fprintf(w, "  %s status-page remove ID\n", Program)
}

func runStatusPageAdd(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "status-page add", "[flags]")
	dsn := databaseFlag(fs)
	orgName := orgFlag(fs)
	slug := fs.String("slug", "", "the page's URL segment: lowercase letters, digits and hyphens")
	title := fs.String("title", "", "shown at the top of the page")
	description := fs.String("description", "", "shown under the title")
	checksFlag := fs.String("checks", "", "comma-separated check ids, in the order the page shows them")
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	if *slug == "" {
		return usagef(fs.Usage, "--slug is required")
	}
	if *title == "" {
		return usagef(fs.Usage, "--title is required")
	}
	checks, err := parseCheckIDs(*checksFlag, fs.Usage)
	if err != nil {
		return err
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		org, err := organization(ctx, st, *orgName, fs.Usage)
		if err != nil {
			return err
		}
		page, err := st.Org(org.ID).AddStatusPage(ctx, model.StatusPage{
			Slug: *slug, Title: *title, Description: *description, Enabled: true, Checks: checks,
		})
		if err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "status page %s added to %s (id %d)\n", page.Slug, org.Name, page.ID)
		return nil
	})
}

func runStatusPageList(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "status-page list", "[flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return usagef(fs.Usage, "unexpected argument %q", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		pages, err := st.Across().StatusPagesAcrossOrganizations(ctx)
		if err != nil {
			return err
		}
		names, err := organizationNames(ctx, st)
		if err != nil {
			return err
		}
		w := tabwriter.NewWriter(e.stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tORG\tSLUG\tTITLE\tENABLED\tCHECKS")
		for _, p := range pages {
			fmt.Fprintf(w, "%d\t%s\t%s\t%s\t%s\t%s\n",
				p.ID, names[p.OrgID], p.Slug, p.Title, yesNo(p.Enabled), joinCheckIDs(p.Checks))
		}
		return w.Flush()
	})
}

func runStatusPageRemove(ctx context.Context, e env, args []string) error {
	fs := newFlagSet(e.stderr, "status-page remove", "ID [flags]")
	dsn := databaseFlag(fs)
	rest, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return usagef(fs.Usage, "status-page remove takes exactly one page id")
	}
	id, err := strconv.ParseInt(rest[0], 10, 64)
	if err != nil {
		return usagef(fs.Usage, "%q is not a status page id", rest[0])
	}
	return withStore(ctx, *dsn, fs.Usage, func(ctx context.Context, st *store.Store) error {
		// Found across organizations, removed through the one that holds it:
		// the operator names a page by the id `status-page list` printed,
		// and the delete is still scoped to one tenant.
		page, err := st.Across().StatusPageAcrossOrganizations(ctx, id)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("no status page %d", id)
		}
		if err != nil {
			return err
		}
		if err := st.Org(page.OrgID).DeleteStatusPage(ctx, id); err != nil {
			return err
		}
		fmt.Fprintf(e.stdout, "removed %s\n", page.Slug)
		return nil
	})
}

// parseCheckIDs turns "1,2,3" into check ids. An empty string is a page with
// no checks yet, not a mistake in the invocation.
func parseCheckIDs(list string, usage func()) ([]int64, error) {
	list = strings.TrimSpace(list)
	if list == "" {
		return nil, nil
	}
	var ids []int64
	for _, field := range strings.Split(list, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(field), 10, 64)
		if err != nil {
			return nil, usagef(usage, "%q is not a check id", strings.TrimSpace(field))
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// joinCheckIDs is parseCheckIDs' inverse, for status-page list's table.
func joinCheckIDs(ids []int64) string {
	if len(ids) == 0 {
		return "-"
	}
	words := make([]string, len(ids))
	for i, id := range ids {
		words[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(words, ",")
}
