package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

const pollEvery = 3 * time.Second

// waiting is the flags of commands that start a deploy.
type waiting struct {
	wait    bool
	timeout time.Duration
	key     string
}

func (w *waiting) flags(cmd *cobra.Command) {
	cmd.Flags().BoolVar(&w.wait, "wait", false, "wait until the release runs, and fail if it does not")
	cmd.Flags().DurationVar(&w.timeout, "timeout", 15*time.Minute, "how long --wait waits")
	cmd.Flags().StringVar(&w.key, "idempotency-key", "", "repeat a request without starting a second deploy (default: a new key)")
}

// start sends the request that makes a deploy. The key makes it safe to send again when the answer was lost.
func (c *command) start(ctx context.Context, w waiting, send func(key *string) (*http.Response, error)) (api.Deploy, error) {
	key := first(w.key, uuid.NewString())
	for attempt := 1; ; attempt++ {
		d, err := api.Do[api.Deploy](send(&key))
		if err == nil || attempt == 3 || !retryable(ctx, err) {
			return d, err
		}
		if err := c.sleep(ctx, pollEvery); err != nil {
			return d, err
		}
	}
}

// retryable reports whether a request that is safe to repeat may work the next time.
func retryable(ctx context.Context, err error) bool {
	var f *api.Failure
	return ctx.Err() == nil && (!errors.As(err, &f) || f.Temporary())
}

// finish prints a started deploy, after waiting for it when asked.
func (c *command) finish(ctx context.Context, client *api.Client, t target, d api.Deploy, w waiting) error {
	if !w.wait {
		return c.show(d, func(w io.Writer) {
			say(w, "Deploy %s of %s to %s is %s.", d.Id, d.Image, d.Environment, d.State)
		})
	}
	d, err := c.await(ctx, client, t, d, w.timeout)
	if err != nil {
		return err
	}
	return c.show(d, func(w io.Writer) { say(w, "Deploy %s is live in %s.", d.Id, d.Environment) })
}

// await follows a deploy to its end. It returns an error unless the release went live.
func (c *command) await(ctx context.Context, client *api.Client, t target, d api.Deploy, timeout time.Duration) (api.Deploy, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout,
		fmt.Errorf("deploy %s did not finish within %s; it is still going on", d.Id, timeout))
	defer cancel()
	var last api.DeployState
	for {
		if d.State != last {
			c.note("Deploy %s: %s", d.Id, d.State)
			last = d.State
		}
		switch d.State {
		case api.DeployStateLive:
			return d, nil
		case api.DeployStateFailed:
			return d, fmt.Errorf("deploy %s failed: %s", d.Id, first(text(d.FailureMessage), text(d.FailureCode), "no reason was given"))
		case api.DeployStateCancelled:
			if why := text(d.FailureMessage); why != "" {
				return d, fmt.Errorf("deploy %s was cancelled: %s", d.Id, why)
			}
			return d, fmt.Errorf("deploy %s was cancelled", d.Id)
		}
		if err := c.sleep(ctx, pollEvery); err != nil {
			return d, stopped(ctx, err)
		}
		next, err := api.Do[api.Deploy](client.GetDeploy(ctx, t.project, t.app, t.env, d.Id))
		switch {
		case err == nil:
			d = next
		case ctx.Err() != nil:
			return d, stopped(ctx, err)
		case !retryable(ctx, err):
			return d, err
		}
	}
}

func stopped(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return err
}

// onTarget runs f on the app and environment the flags name.
func (c *command) onTarget(f func(*cobra.Command, *api.Client, target, []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		t, err := c.target()
		if err != nil {
			return err
		}
		client, err := c.client()
		if err != nil {
			return err
		}
		return f(cmd, client, t, args)
	}
}

func (c *command) deployCmd() *cobra.Command {
	var w waiting
	in := api.DeployInput{}
	var writeToDisk bool
	cmd := &cobra.Command{
		Use:   "deploy <image>",
		Short: "Deploy an image to an environment",
		Long: `Deploy an image, such as ghcr.io/acme/web:v1.4.0, to an environment.

A setting you leave out keeps the value of the app's latest deploy in that environment. The first deploy uses port
8080, health path /, 250 CPU millis and 512 MB of memory.`,
		Example: `  berth deploy ghcr.io/acme/web:v1.4.0 --project shop --app web --env staging --wait`,
		Args:    cobra.ExactArgs(1),
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			ctx := cmd.Context()
			one := 1
			history, err := api.Do[api.DeployList](client.ListDeploys(ctx, t.project, t.app, t.env, &api.ListDeploysParams{Limit: &one}))
			if err != nil {
				return err
			}
			body := api.DeployInput{Port: 8080, HealthPath: "/", CpuMillis: 250, MemoryMb: 512}
			if len(history.Items) > 0 {
				last := history.Items[0]
				body = api.DeployInput{Port: last.Port, HealthPath: last.HealthPath, CpuMillis: last.CpuMillis,
					MemoryMb: last.MemoryMb, WriteToDisk: &last.WriteToDisk}
			}
			body.Image = args[0]
			given := cmd.Flags().Changed
			if given("port") {
				body.Port = in.Port
			}
			if given("health-path") {
				body.HealthPath = in.HealthPath
			}
			if given("cpu") {
				body.CpuMillis = in.CpuMillis
			}
			if given("memory") {
				body.MemoryMb = in.MemoryMb
			}
			if given("write-to-disk") {
				body.WriteToDisk = &writeToDisk
			}
			d, err := c.start(ctx, w, func(key *string) (*http.Response, error) {
				return client.StartDeploy(ctx, t.project, t.app, t.env, &api.StartDeployParams{IdempotencyKey: key}, body)
			})
			if err != nil {
				return err
			}
			return c.finish(ctx, client, t, d, w)
		}),
	}
	c.environmentFlags(cmd)
	w.flags(cmd)
	cmd.Flags().IntVar(&in.Port, "port", 0, "port the app listens on")
	cmd.Flags().StringVar(&in.HealthPath, "health-path", "", "path that answers 200 when the app is ready")
	cmd.Flags().IntVar(&in.CpuMillis, "cpu", 0, "CPU for a copy, in thousandths of a core")
	cmd.Flags().IntVar(&in.MemoryMb, "memory", 0, "memory for a copy, in MB")
	cmd.Flags().BoolVar(&writeToDisk, "write-to-disk", false, "let the app write to its container's own disk")
	return cmd
}

func (c *command) deploysCmd() *cobra.Command {
	var limit int
	var before string
	list := &cobra.Command{
		Use: "list", Short: "List an app's deploys, newest first", Args: cobra.NoArgs,
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, _ []string) error {
			params := &api.ListDeploysParams{Limit: &limit}
			if before != "" {
				id, err := parseID(before, "a deploy")
				if err != nil {
					return err
				}
				params.Before = &id
			}
			l, err := api.Do[api.DeployList](client.ListDeploys(cmd.Context(), t.project, t.app, t.env, params))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, d := range l.Items {
					rows = append(rows, []string{d.Id.String(), string(d.State), d.Image, d.RequestedBy.Name, when(d.CreatedAt)})
				}
				table(w, "Nothing was deployed here yet.", []string{"ID", "STATE", "IMAGE", "BY", "STARTED"}, rows)
				if l.NextBefore != nil {
					say(w, "For older ones, add --before %s", l.NextBefore)
				}
			})
		}),
	}
	c.environmentFlags(list)
	list.Flags().IntVar(&limit, "limit", 20, "how many to list")
	list.Flags().StringVar(&before, "before", "", "list the deploys older than this one")

	show := &cobra.Command{
		Use: "show <deploy ID>", Short: "Show one deploy", Args: cobra.ExactArgs(1),
		RunE: c.onDeploy(func(cmd *cobra.Command, client *api.Client, t target, id uuid.UUID) error {
			d, err := api.Do[api.Deploy](client.GetDeploy(cmd.Context(), t.project, t.app, t.env, id))
			if err != nil {
				return err
			}
			return c.show(d, func(w io.Writer) {
				fields(w, "ID", d.Id.String(), "State", string(d.State), "Failure", text(d.FailureMessage), "Image", d.Image,
					"Digest", d.Digest, "Port", strconv.Itoa(d.Port), "Health path", d.HealthPath,
					"CPU", fmt.Sprintf("%dm", d.CpuMillis), "Memory", fmt.Sprintf("%d MB", d.MemoryMb),
					"Writes to disk", strconv.FormatBool(d.WriteToDisk), "Requested by", d.RequestedBy.Name,
					"Created", when(d.CreatedAt), "Started", whenever(d.StartedAt), "Finished", whenever(d.FinishedAt))
			})
		}),
	}
	c.environmentFlags(show)

	cancel := &cobra.Command{
		Use: "cancel <deploy ID>", Short: "Cancel a deploy that has not started", Args: cobra.ExactArgs(1),
		RunE: c.onDeploy(func(cmd *cobra.Command, client *api.Client, t target, id uuid.UUID) error {
			d, err := api.Do[api.Deploy](client.CancelDeploy(cmd.Context(), t.project, t.app, t.env, id))
			if err != nil {
				return err
			}
			return c.show(d, func(w io.Writer) { say(w, "Deploy %s is %s.", d.Id, d.State) })
		}),
	}
	c.environmentFlags(cancel)

	var timeout time.Duration
	wait := &cobra.Command{
		Use: "wait [deploy ID]", Short: "Wait for a deploy, by default the latest, and fail if it fails", Args: cobra.MaximumNArgs(1),
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			var d api.Deploy
			if len(args) == 1 {
				id, err := parseID(args[0], "a deploy")
				if err != nil {
					return err
				}
				if d, err = api.Do[api.Deploy](client.GetDeploy(cmd.Context(), t.project, t.app, t.env, id)); err != nil {
					return err
				}
			} else {
				one := 1
				l, err := api.Do[api.DeployList](client.ListDeploys(cmd.Context(), t.project, t.app, t.env, &api.ListDeploysParams{Limit: &one}))
				if err != nil {
					return err
				}
				if len(l.Items) == 0 {
					return fmt.Errorf("nothing was deployed to %s yet", t.env)
				}
				d = l.Items[0]
			}
			return c.finish(cmd.Context(), client, t, d, waiting{wait: true, timeout: timeout})
		}),
	}
	c.environmentFlags(wait)
	wait.Flags().DurationVar(&timeout, "timeout", 15*time.Minute, "how long to wait")
	return group("deploys", "See and follow deploys", list, show, wait, cancel)
}

func (c *command) onDeploy(f func(*cobra.Command, *api.Client, target, uuid.UUID) error) func(*cobra.Command, []string) error {
	return c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
		id, err := parseID(args[0], "a deploy")
		if err != nil {
			return err
		}
		return f(cmd, client, t, id)
	})
}

func (c *command) promoteCmd() *cobra.Command {
	var w waiting
	cmd := &cobra.Command{
		Use: "promote", Short: "Run in production exactly what staging runs now", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, app, err := c.appName()
			if err != nil {
				return err
			}
			client, err := c.client()
			if err != nil {
				return err
			}
			d, err := c.start(cmd.Context(), w, func(key *string) (*http.Response, error) {
				return client.PromoteRelease(cmd.Context(), project, app, &api.PromoteReleaseParams{IdempotencyKey: key})
			})
			if err != nil {
				return err
			}
			return c.finish(cmd.Context(), client, target{project, app, api.Production}, d, w)
		},
	}
	c.appFlags(cmd)
	w.flags(cmd)
	return cmd
}

func (c *command) rollbackCmd() *cobra.Command {
	var w waiting
	cmd := &cobra.Command{
		Use: "rollback <deploy ID>", Short: "Run an earlier release again", Args: cobra.ExactArgs(1),
		Long: `Run a release again that was live in the environment. Find its ID with "berth deploys list". Plain variables go
back to their values of that time; secrets keep their current ones.`,
		RunE: c.onDeploy(func(cmd *cobra.Command, client *api.Client, t target, id uuid.UUID) error {
			d, err := c.start(cmd.Context(), w, func(key *string) (*http.Response, error) {
				return client.RollbackRelease(cmd.Context(), t.project, t.app, t.env,
					&api.RollbackReleaseParams{IdempotencyKey: key}, api.RollbackInput{DeployId: id})
			})
			if err != nil {
				return err
			}
			return c.finish(cmd.Context(), client, t, d, w)
		}),
	}
	c.environmentFlags(cmd)
	w.flags(cmd)
	return cmd
}
