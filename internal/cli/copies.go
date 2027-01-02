package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

var copyStates = map[api.DatabaseCopyState]string{
	api.DatabaseCopyStateQueued:  "waiting for its turn",
	api.DatabaseCopyStateRunning: "being made",
	api.DatabaseCopyStateExpired: "deleted after 7 days",
}

func (c *command) copiesCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List the copies made of a project's databases, newest first", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			l, err := api.Do[api.DatabaseCopyList](client.ListDatabaseCopies(cmd.Context(), project))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				if !l.Available {
					say(w, "This Berth cannot make database copies.")
				}
				rows := [][]string{}
				for _, x := range l.Items {
					size := "-"
					if x.SizeBytes != nil {
						size = figure(*x.SizeBytes, api.MetricChartUnitBytes)
					}
					rows = append(rows, []string{x.Id.String(), string(x.Environment), first(copyStates[x.State], string(x.State)), size, when(x.CreatedAt), whenever(x.ExpiresAt), x.RequestedByName})
				}
				table(w, "No copies yet.", []string{"ID", "DATABASE", "STATE", "SIZE", "ASKED", "KEPT UNTIL", "BY"}, rows)
				for _, x := range l.Items {
					if p := text(x.Problem); p != "" {
						say(w, "\n%s: %s", x.Id, oneLine(p))
					}
				}
			})
		}),
	}
	c.projectFlag(list)

	var wait bool
	var timeout time.Duration
	create := &cobra.Command{
		Use: "create", Short: "Make a copy of a Postgres database to download", Args: cobra.NoArgs,
		Long: `Make a copy of a project's Postgres database in one environment. It works while the apps are stopped too. The copy is one
file for pg_restore, kept for 7 days; a project can make 3 a day. Every owner gets an email when it is ready.`,
		Example: `  berth copies create --project shop --env production --wait`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, env, err := c.environmentTarget()
			if err != nil {
				return err
			}
			client, err := c.client()
			if err != nil {
				return err
			}
			x, err := api.Do[api.DatabaseCopy](client.CreateDatabaseCopy(cmd.Context(), project, api.CreateDatabaseCopy{Environment: env}))
			if err != nil {
				return err
			}
			if !wait {
				return c.show(x, func(w io.Writer) {
					say(w, "Copying the %s database. See how far it is with: berth copies list --project %s", x.Environment, project)
				})
			}
			c.note("Copying the %s database.", x.Environment)
			if x, err = c.awaitCopy(cmd.Context(), client, project, x, timeout); err != nil {
				return err
			}
			return c.show(x, func(w io.Writer) {
				say(w, "The copy is ready. Download it with: berth copies download %s --project %s", x.Id, project)
			})
		},
	}
	c.projectFlag(create)
	c.environmentFlag(create)
	create.Flags().BoolVar(&wait, "wait", false, "wait until the copy is ready, and fail if it does not work")
	create.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "how long --wait waits")

	var file string
	download := &cobra.Command{
		Use: "download <copy ID>", Short: "Download a copy of a database", Args: cobra.ExactArgs(1),
		Long: `Download a copy of a database into a file that only you can read; on Windows, whoever can read the folder can read it. A
file that exists is never replaced. The copy holds everything in the database, so keep it safe.

Put it into an empty database with pg_restore from PostgreSQL 18 or newer:
  pg_restore --no-owner --no-acl --dbname="$DATABASE_URL" <file>`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := parseID(args[0], "a copy")
				if err != nil {
					return err
				}
				d, err := api.Do[api.DatabaseCopyDownload](client.DownloadDatabaseCopy(cmd.Context(), project, id))
				if err != nil {
					return err
				}
				name, err := saveAs(file, d.FileName)
				if err != nil {
					return err
				}
				size, err := c.download(cmd.Context(), d.Url, name)
				if err != nil {
					return err
				}
				return c.show(map[string]any{"file": name, "size_bytes": size}, func(w io.Writer) {
					say(w, "Saved %s, %s.", name, figure(float64(size), api.MetricChartUnitBytes))
				})
			})(cmd, nil)
		},
	}
	c.projectFlag(download)
	download.Flags().StringVar(&file, "file", "", "where to save it (default: the copy's own name, in this folder)")
	return group("copies", "Make and download copies of a project's databases", list, create, download)
}

// saveAs is the file a download goes to. The name from the API may only name a file in this folder.
func saveAs(chosen, named string) (string, error) {
	if chosen != "" {
		return chosen, nil
	}
	if named != filepath.Base(named) || strings.ContainsAny(named, `/\:`) || strings.HasPrefix(named, ".") {
		return "", fmt.Errorf("the API named an unsafe file, %q; choose one with --file", named)
	}
	return named, nil
}

// awaitCopy follows a copy to its end. It returns an error unless the file was made.
func (c *command) awaitCopy(ctx context.Context, client *api.Client, project string, x api.DatabaseCopy, timeout time.Duration) (api.DatabaseCopy, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, fmt.Errorf("copy %s was not ready within %s; it is still going on", x.Id, timeout))
	defer cancel()
	for {
		switch x.State {
		case api.DatabaseCopyStateReady:
			return x, nil
		case api.DatabaseCopyStateFailed, api.DatabaseCopyStateExpired:
			return x, fmt.Errorf("copy %s failed: %s", x.Id, first(oneLine(text(x.Problem)), "no reason was given"))
		}
		if err := c.sleep(ctx, pollEvery); err != nil {
			return x, stopped(ctx, err)
		}
		l, err := api.Do[api.DatabaseCopyList](client.ListDatabaseCopies(ctx, project))
		switch {
		case err == nil:
			i := slices.IndexFunc(l.Items, func(y api.DatabaseCopy) bool { return y.Id == x.Id })
			if i < 0 {
				return x, fmt.Errorf("copy %s is no longer listed", x.Id)
			}
			x = l.Items[i]
		case ctx.Err() != nil:
			return x, stopped(ctx, err)
		case !retryable(ctx, err):
			return x, err
		}
	}
}

// download saves the file at address as name. The address itself is the permission, so it goes into no message and the
// request carries no token. The name appears only once the whole file is there.
func (c *command) download(ctx context.Context, address, name string) (size int64, err error) {
	if !api.SafeAddress(address) {
		return 0, errors.New("the API named an unsafe download address")
	}
	if _, err := os.Lstat(name); err == nil {
		return 0, fmt.Errorf("%s exists already; choose another name with --file", name)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, errors.New("the API named an unusable download address")
	}
	hc := *c.http
	hc.Timeout = 0 // a large file takes longer than any API request; Ctrl+C ends it
	resp, err := hc.Do(req)
	if err != nil {
		return 0, fmt.Errorf("download the file: %w", api.WithoutAddress(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("the file store answered %d; run the command again", resp.StatusCode)
	}
	part, err := os.CreateTemp(filepath.Dir(name), ".berth-*.part") // readable only by its owner, except on Windows
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = part.Close()
		_ = os.Remove(part.Name())
	}()
	if size, err = io.Copy(part, resp.Body); err != nil {
		return 0, fmt.Errorf("the download broke off: %w", api.WithoutAddress(err))
	}
	if err := part.Close(); err != nil {
		return 0, err
	}
	// Link refuses a name that appeared meanwhile. Some file systems have no links, and there Rename has to do.
	if err := os.Link(part.Name(), name); errors.Is(err, os.ErrExist) {
		return 0, fmt.Errorf("%s exists already; choose another name with --file", name)
	} else if err != nil {
		return size, os.Rename(part.Name(), name)
	}
	return size, nil
}
