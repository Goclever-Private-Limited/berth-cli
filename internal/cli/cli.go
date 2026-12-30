// Package cli holds berth's commands. Each one calls the API and prints the answer, as text or as JSON.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
	"github.com/Goclever-Private-Limited/berth-cli/internal/settings"
)

const releasesURL = "https://github.com/Goclever-Private-Limited/berth-cli/releases"

// Environment variables the CLI reads.
const (
	envURL         = "DEPLOYER_API_URL"
	envToken       = "DEPLOYER_TOKEN" // #nosec G101 -- the variable's name
	envProject     = "DEPLOYER_PROJECT"
	envApp         = "DEPLOYER_APP"
	envEnvironment = "DEPLOYER_ENVIRONMENT"
)

// command is one run of the CLI: its flags, and the parts of the machine that tests replace.
type command struct {
	version string
	in      io.Reader
	out     io.Writer
	err     io.Writer
	http    *http.Client

	interactive  bool // a person is at the keyboard
	openBrowser  func(string) error
	readPassword func() (string, error)
	sleep        func(context.Context, time.Duration) error

	apiURL, output            string
	project, app, environment string
}

// Main runs the CLI and returns its exit code.
func Main(ctx context.Context, version string, args []string) int {
	fd := int(os.Stdin.Fd()) // #nosec G115 -- a file descriptor fits an int
	c := &command{
		version: strings.TrimPrefix(version, "v"), in: os.Stdin, out: os.Stdout, err: os.Stderr, http: api.HTTPClient(),
		interactive: term.IsTerminal(fd), openBrowser: openBrowser,
		readPassword: func() (string, error) { b, err := term.ReadPassword(fd); return string(b), err },
		sleep:        sleep,
	}
	return c.run(ctx, args)
}

func (c *command) run(ctx context.Context, args []string) int {
	root := c.root()
	root.SetArgs(args)
	root.SetIn(c.in)
	root.SetOut(c.out)
	root.SetErr(c.err)
	err := root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	c.printError(c.explain(err))
	return 1
}

func (c *command) root() *cobra.Command {
	root := &cobra.Command{
		Use:   "berth",
		Short: "Deploy container images from a terminal or a pipeline",
		Long: `berth deploys container images from a terminal or a pipeline.

Sign in with "berth login <API address>". In a pipeline, set DEPLOYER_API_URL and DEPLOYER_TOKEN instead.
DEPLOYER_PROJECT, DEPLOYER_APP and DEPLOYER_ENVIRONMENT stand in for --project, --app and --env.`,
		SilenceUsage: true, SilenceErrors: true,
		PersistentPreRunE: func(*cobra.Command, []string) error {
			if c.output != "text" && c.output != "json" {
				return fmt.Errorf("--output must be text or json, not %q", c.output)
			}
			return nil
		},
	}
	root.CompletionOptions.HiddenDefaultCmd = true
	root.PersistentFlags().StringVar(&c.apiURL, "api", "", "API address (default: "+envURL+", then the one saved by login)")
	root.PersistentFlags().StringVarP(&c.output, "output", "o", "text", "how to print the answer: text or json")
	root.AddCommand(
		c.loginCmd(), c.logoutCmd(), c.whoamiCmd(), c.terminalsCmd(), c.versionCmd(),
		c.projectsCmd(), c.regionsCmd(), c.environmentsCmd(), c.appsCmd(),
		c.deployCmd(), c.deploysCmd(), c.promoteCmd(), c.rollbackCmd(), c.statusCmd(), c.logsCmd(), c.metricsCmd(), c.scalingCmd(),
		c.variablesCmd(), c.secretsCmd(), c.servicesCmd(), c.copiesCmd(), c.registryCmd(), c.domainsCmd(),
		c.planCmd(), c.ordersCmd(), c.creditCmd(),
		c.membersCmd(), c.invitationsCmd(), c.tokensCmd(), c.auditCmd(),
	)
	return root
}

// address finds the API's address. There is no default: a token must never go somewhere nobody chose.
func (c *command) address() (string, error) {
	raw := first(c.apiURL, os.Getenv(envURL))
	if raw == "" {
		f, err := settings.Load()
		if err != nil {
			return "", err
		}
		raw = f.APIURL
	}
	if raw == "" {
		return "", fmt.Errorf("no API address: run \"berth login <API address>\", or set %s", envURL)
	}
	return api.CheckURL(raw)
}

// anonymous returns a client for the requests that need no sign-in.
func (c *command) anonymous() (*api.Client, error) {
	addr, err := c.address()
	if err != nil {
		return nil, err
	}
	return api.New(addr, "", c.version, c.http)
}

// client returns a client that is signed in, with DEPLOYER_TOKEN before the token saved by login.
func (c *command) client() (*api.Client, error) {
	addr, err := c.address()
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(os.Getenv(envToken))
	if token == "" {
		if token, err = settings.Token(addr); err != nil {
			return nil, err
		}
	}
	if token == "" {
		return nil, fmt.Errorf("you are not signed in to %s: run \"berth login\", or set %s", addr, envToken)
	}
	return api.New(addr, token, c.version, c.http)
}

func (c *command) projectFlag(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&c.project, "project", "p", "", "project name (default: "+envProject+")")
}

func (c *command) appFlags(cmd *cobra.Command) {
	c.projectFlag(cmd)
	cmd.Flags().StringVarP(&c.app, "app", "a", "", "app name (default: "+envApp+")")
}

func (c *command) environmentFlags(cmd *cobra.Command) {
	c.appFlags(cmd)
	c.environmentFlag(cmd)
}

func (c *command) environmentFlag(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&c.environment, "env", "e", "", "environment, staging or production (default: "+envEnvironment+")")
}

func (c *command) projectName() (string, error) {
	return need(c.project, envProject, "project")
}

func (c *command) appName() (project, app string, err error) {
	if project, err = c.projectName(); err != nil {
		return "", "", err
	}
	app, err = need(c.app, envApp, "app")
	return project, app, err
}

// target is one app in one environment.
type target struct {
	project, app string
	env          api.EnvironmentName
}

func (c *command) target() (target, error) {
	project, app, err := c.appName()
	if err != nil {
		return target{}, err
	}
	raw, err := need(c.environment, envEnvironment, "env")
	if err != nil {
		return target{}, err
	}
	env, err := environment(raw)
	return target{project, app, env}, err
}

func environment(raw string) (api.EnvironmentName, error) {
	env := api.EnvironmentName(raw)
	if !env.Valid() {
		return "", fmt.Errorf("the environment must be staging or production, not %q", raw)
	}
	return env, nil
}

func need(flag, variable, name string) (string, error) {
	v := first(flag, os.Getenv(variable))
	if v == "" {
		return "", fmt.Errorf("say which %s: use --%s or set %s", strings.Replace(name, "env", "environment", 1), name, variable)
	}
	// Names go into the request's path, so anything that could change the path is refused here already.
	if strings.ContainsAny(v, "/\\?#%") || strings.Trim(v, ".") == "" {
		return "", fmt.Errorf("%q is not a valid name", v)
	}
	return v, nil
}

func first(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-t.C:
		return nil
	}
}

// explain turns the API's answer into what to do next.
func (c *command) explain(err error) error {
	var f *api.Failure
	if !errors.As(err, &f) {
		return err
	}
	switch {
	case f.Status == http.StatusUpgradeRequired:
		return fmt.Errorf("%w You have %s. Get the new version from %s", err, c.version, releasesURL)
	case f.Status == http.StatusUnauthorized && os.Getenv(envToken) != "":
		return fmt.Errorf("the API refused the token in %s; it may be revoked or expired: %w", envToken, err)
	case f.Status == http.StatusUnauthorized:
		return fmt.Errorf("%w Run \"berth login\"", err)
	}
	return err
}

func (c *command) printError(err error) {
	if c.output != "json" {
		_, _ = fmt.Fprintln(c.err, "Error:", clean(err.Error()))
		return
	}
	body := map[string]any{"message": err.Error()}
	var f *api.Failure
	if errors.As(err, &f) && f.Code != "" {
		body["code"] = f.Code
	}
	enc := json.NewEncoder(c.err)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"error": body})
}
