package cli

import (
	"encoding/json"
	"io"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

func (c *command) statusCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use: "status", Short: "Show whether an app runs, and its copies", Args: cobra.NoArgs,
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, _ []string) error {
			s, err := api.Do[api.AppStatus](client.GetAppStatus(cmd.Context(), t.project, t.app, t.env))
			if err != nil {
				return err
			}
			return c.show(s, func(w io.Writer) {
				if !s.Deployed {
					say(w, "%s is not deployed to %s.", t.app, t.env)
					return
				}
				say(w, "%s in %s: %d of %d copies ready.", t.app, t.env, s.Ready, s.Desired)
				if m := text(s.Message); m != "" {
					say(w, "%s", m)
				}
				if s.WithoutRoom > 0 {
					say(w, "The cluster has no room for %d of its copies now. They start by themselves when there is.", s.WithoutRoom)
				}
				rows := [][]string{}
				for _, p := range s.Copies {
					rows = append(rows, []string{p.Name, p.Phase, strconv.FormatBool(p.Ready), strconv.Itoa(p.Restarts), when(p.StartedAt)})
				}
				table(w, "No copy is running.", []string{"COPY", "PHASE", "READY", "RESTARTS", "STARTED"}, rows)
			})
		}),
	}
	c.environmentFlags(cmd)
	return cmd
}

const followEvery = 2 * time.Second

func (c *command) logsCmd() *cobra.Command {
	var follow, previous bool
	var tail int
	var filter, copyName string
	cmd := &cobra.Command{
		Use: "logs", Short: "Show an app's recent log lines", Args: cobra.NoArgs,
		Long: `Show recent log lines of one running copy, by default a ready one. "berth status" lists the copies. After a crash,
--previous shows what the last run left behind. Lines of a copy that was removed are gone.

With --output json, --follow prints one JSON object per line.`,
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, _ []string) error {
			ctx := cmd.Context()
			params := &api.ReadLogsParams{Tail: &tail, Previous: &previous}
			if filter != "" {
				params.Filter = &filter
			}
			if copyName != "" {
				params.Copy = &copyName
			}
			read := func() (api.Logs, error) {
				return api.Do[api.Logs](client.ReadLogs(ctx, t.project, t.app, t.env, params))
			}
			got, err := read()
			if err != nil {
				return err
			}
			if !follow {
				return c.show(got, func(w io.Writer) {
					printLines(w, got.Lines)
					if len(got.Lines) == 0 {
						c.note("No log lines.")
					}
				})
			}
			var seen []api.LogLine
			from := got.Copy
			for {
				if got.Copy != from {
					c.note("Now following copy %s", got.Copy)
					from, seen = got.Copy, nil
				}
				if err := c.follow(unseen(seen, got.Lines)); err != nil {
					return err
				}
				if len(got.Lines) > 0 {
					seen = got.Lines
				}
				if err := c.sleep(ctx, followEvery); err != nil {
					return nil //nolint:nilerr // Ctrl-C is how following ends
				}
				next, err := read()
				switch {
				case err == nil:
					got = next
				case ctx.Err() != nil:
					return nil
				case !retryable(ctx, err):
					return err
				}
			}
		}),
	}
	c.environmentFlags(cmd)
	cmd.Flags().BoolVarP(&follow, "follow", "f", false, "keep printing new lines until you press Ctrl-C")
	cmd.Flags().BoolVar(&previous, "previous", false, "show the copy's last run instead of its current one")
	cmd.Flags().IntVar(&tail, "tail", 200, "how many lines to read at a time, up to 2000")
	cmd.Flags().StringVar(&filter, "filter", "", "only lines that contain this text")
	cmd.Flags().StringVar(&copyName, "copy", "", "the copy to read, from berth status")
	cmd.MarkFlagsMutuallyExclusive("follow", "previous")
	return cmd
}

func (c *command) follow(lines []api.LogLine) error {
	if c.output != "json" {
		printLines(c.out, lines)
		return nil
	}
	enc := json.NewEncoder(c.out)
	enc.SetEscapeHTML(false)
	for _, l := range lines {
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	return nil
}

func printLines(w io.Writer, lines []api.LogLine) {
	for _, l := range lines {
		say(w, "%s  %s", l.At.Local().Format("2006-01-02 15:04:05"), l.Text)
	}
}

// unseen returns the lines of now that before does not end with. Each answer holds the newest lines, so the end of
// one is the start of the next.
func unseen(before, now []api.LogLine) []api.LogLine {
	for n := min(len(before), len(now)); n > 0; n-- {
		tail, same := before[len(before)-n:], true
		for i := range tail {
			if !tail[i].At.Equal(now[i].At) || tail[i].Text != now[i].Text {
				same = false
				break
			}
		}
		if same {
			return now[n:]
		}
	}
	if len(before) == 0 {
		return now
	}
	// So many lines came in between that the answers do not touch.
	last := before[len(before)-1].At
	for i, l := range now {
		if l.At.After(last) {
			return now[i:]
		}
	}
	return nil
}
