package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
	"github.com/Goclever-Private-Limited/berth-cli/internal/settings"
	"github.com/Goclever-Private-Limited/berth-cli/internal/signin"
)

func (c *command) loginCmd() *cobra.Command {
	var noBrowser bool
	cmd := &cobra.Command{
		Use:   "login [API address]",
		Short: "Sign in with your browser",
		Long: `Sign in with your browser. berth prints a link that carries a one-time code, and opens it. The browser may be on another
machine. Approve only a sign-in that you started yourself just now.

The token is kept in the system keychain. In a pipeline, set DEPLOYER_TOKEN to a project token instead.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				c.apiURL = args[0]
			}
			ctx := cmd.Context()
			addr, err := c.address()
			if err != nil {
				return err
			}
			// Before the person approves anything, make sure the token has somewhere to go.
			if err := settings.CheckKeychain(); err != nil {
				return err
			}
			client, err := c.anonymous()
			if err != nil {
				return err
			}
			how, err := api.Do[api.CliSignIn](client.GetCliSignIn(ctx))
			if err != nil {
				return err
			}
			flow := signin.Flow{Settings: how, HTTP: c.http, Sleep: c.sleep}
			code, err := flow.Start(ctx)
			if err != nil {
				return err
			}
			c.note("Your code is %s\nOpen this page and approve the sign-in:\n  %s", code.UserCode, code.Link())
			if c.interactive && !noBrowser {
				if err := c.openBrowser(code.Link()); err != nil {
					c.note("The browser did not open; copy the address instead.")
				}
			}
			idToken, err := flow.Wait(ctx, code)
			if err != nil {
				return err
			}
			session, err := api.Do[api.CliSession](client.CreateCliSession(ctx, api.CreateCliSession{IdToken: idToken}))
			if err != nil {
				return err
			}
			old, _ := settings.Token(addr)
			if err := settings.SaveToken(addr, session.Token); err != nil {
				return err
			}
			if err := settings.Save(settings.File{APIURL: addr}); err != nil {
				return err
			}
			if old != "" { // the earlier sign-in on this machine is of no more use
				if previous, err := api.New(addr, old, c.version, c.http); err == nil {
					_, _ = api.Do[api.Logout](previous.Logout(ctx))
				}
			}
			if os.Getenv(envToken) != "" {
				c.note("%s is set, so other commands use that token and not this sign-in.", envToken)
			}
			return c.show(map[string]any{"user": session.User, "expires_at": session.ExpiresAt, "api_url": addr}, func(w io.Writer) {
				say(w, "Signed in as %s until %s.", session.User.Email, when(session.ExpiresAt))
			})
		},
	}
	cmd.Flags().BoolVar(&noBrowser, "no-browser", false, "only print the address")
	return cmd
}

func (c *command) logoutCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use: "logout", Short: "Sign out on this machine", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			addr, err := c.address()
			if err != nil {
				return err
			}
			token, err := settings.Token(addr) // the saved sign-in, never DEPLOYER_TOKEN
			if err != nil {
				return err
			}
			if token == "" {
				return fmt.Errorf("you are not signed in to %s", addr)
			}
			client, err := api.New(addr, token, c.version, c.http)
			if err != nil {
				return err
			}
			end := client.Logout
			if all {
				end = client.LogoutAll
			}
			_, callErr := api.Do[api.Logout](end(cmd.Context()))
			if err := settings.DeleteToken(addr); err != nil {
				return err
			}
			var f *api.Failure
			if callErr != nil && (!errors.As(callErr, &f) || f.Status != http.StatusUnauthorized) {
				return fmt.Errorf("the token was removed from this machine, but the API did not end the sign-in: %w", callErr)
			}
			if all {
				return c.done("Signed out everywhere, in browsers and terminals.")
			}
			return c.done("Signed out of %s.", addr)
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "also sign out every browser and other terminal")
	return cmd
}

func (c *command) whoamiCmd() *cobra.Command {
	return &cobra.Command{
		Use: "whoami", Short: "Show the account you are signed in with", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := c.client()
			if err != nil {
				return err
			}
			me, err := api.Do[api.User](client.GetMe(cmd.Context()))
			if err != nil {
				return err
			}
			return c.show(me, func(w io.Writer) { fields(w, "Email", me.Email, "Name", me.Name, "ID", me.Id.String()) })
		},
	}
}

func (c *command) versionCmd() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use: "version", Short: "Show berth's version", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !check {
				return c.show(map[string]string{"version": c.version}, func(w io.Writer) { say(w, "berth %s", c.version) })
			}
			client, err := c.anonymous()
			if err != nil {
				return err
			}
			s, err := api.Do[api.CliSupport](client.GetCliSupport(cmd.Context()))
			if err != nil {
				return err
			}
			return c.show(map[string]string{"version": c.version, "minimum_version": s.MinimumVersion}, func(w io.Writer) {
				say(w, "berth %s\nThe API supports %s and later.", c.version, s.MinimumVersion)
			})
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "also ask the API for the oldest version it supports")
	return cmd
}

// openBrowser opens an address that signin has already checked to be http or https.
func openBrowser(link string) error {
	name, args := "xdg-open", []string{link}
	switch runtime.GOOS {
	case "darwin":
		name = "open"
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", link}
	}
	cmd := exec.Command(name, args...) //nolint:gosec,noctx // fixed programs and a checked address, no shell; the browser outlives berth
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
