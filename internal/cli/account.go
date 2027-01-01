package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/google/uuid"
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

The token is kept in the system keychain. In a pipeline, set BERTH_TOKEN to a project token instead.`,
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
			flow := signin.Flow{Settings: how, HTTP: c.http, Sleep: c.sleep, Device: deviceName(), Client: "berth/" + c.version}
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
			token, err := flow.Wait(ctx, code)
			if err != nil {
				return err
			}
			expires := time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)
			signedIn, err := api.New(addr, token.AccessToken, c.version, c.http)
			if err != nil {
				return err
			}
			// The token is given out once, so it is kept before anything else can fail.
			old, _ := settings.Token(addr)
			if err := settings.SaveToken(addr, token.AccessToken); err != nil {
				return err
			}
			if err := settings.Save(settings.File{APIURL: addr}); err != nil {
				return err
			}
			if old != "" { // the earlier sign-in on this machine is of no more use
				if previous, err := api.New(addr, old, c.version, c.http); err == nil {
					_ = api.Done(previous.Logout(ctx))
				}
			}
			me, err := api.Do[api.User](signedIn.GetMe(ctx))
			if err != nil {
				return fmt.Errorf("you are signed in, but the API did not say as whom: %w", err)
			}
			if os.Getenv(envToken) != "" {
				c.note("%s is set, so other commands use that token and not this sign-in.", envToken)
			}
			// A new account gets its first project here, as it does in the web app. The sign-in does not depend on it,
			// so every failure is ignored: an API from before this has no such address at all.
			started, firstErr := api.Do[api.FirstProject](signedIn.CreateFirstProject(ctx))
			if err := c.show(map[string]any{"user": me, "expires_at": expires, "api_url": addr}, func(w io.Writer) {
				say(w, "Signed in as %s until %s.", me.Email, when(expires))
			}); err != nil {
				return err
			}
			if p := started.Project; firstErr == nil && p != nil {
				c.note("Made your first project, %q, with the name %s.", p.DisplayName, p.Name)
			}
			return nil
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
			token, err := settings.Token(addr) // the saved sign-in, never BERTH_TOKEN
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
			callErr := api.Done(end(cmd.Context()))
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

// deviceName is what the person who approves a sign-in, and the list of terminals, call this machine.
func deviceName() string {
	name, err := os.Hostname()
	if err != nil {
		return ""
	}
	return name
}

func (c *command) terminalsCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "Show where you are signed in with berth", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := c.client()
			if err != nil {
				return err
			}
			l, err := api.Do[api.TerminalList](client.ListTerminals(cmd.Context()))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, t := range l.Items {
					name := oneLine(t.DeviceName)
					if t.Current {
						name += " (this one)"
					}
					rows = append(rows, []string{t.Id.String(), name, oneLine(t.Client), when(t.LastSeenAt), when(t.ExpiresAt)})
				}
				table(w, "You are not signed in on any terminal.", []string{"ID", "DEVICE", "CLIENT", "LAST USED", "ENDS"}, rows)
			})
		},
	}
	end := &cobra.Command{
		Use: "end <id>", Short: "Sign one terminal out", Args: cobra.ExactArgs(1),
		Long: `Sign one terminal out, for example a machine you lost. "berth terminals list" shows the IDs.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := uuid.Parse(args[0])
			if err != nil {
				return fmt.Errorf("%q is not a terminal's ID; see berth terminals list", args[0])
			}
			client, err := c.client()
			if err != nil {
				return err
			}
			if err := api.Done(client.EndTerminal(cmd.Context(), id)); err != nil {
				return err
			}
			return c.done("Signed that terminal out.")
		},
	}
	return group("terminals", "See and end your sign-ins with berth", list, end)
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
