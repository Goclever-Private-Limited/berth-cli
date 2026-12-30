package cli

import (
	"encoding/base64"
	"errors"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

// changed prints what a change of a variable started: a running app gets a new deploy, others wait for theirs.
func (c *command) changed(v any, d *api.Deploy, what string) error {
	return c.show(v, func(w io.Writer) {
		if d != nil {
			say(w, "%s The app is being deployed again: %s", what, d.Id)
			return
		}
		say(w, "%s It applies from the next deploy.", what)
	})
}

func (c *command) variablesCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List variables, and the names of secrets", Args: cobra.NoArgs,
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, _ []string) error {
			l, err := api.Do[api.VariableList](client.ListVariables(cmd.Context(), t.project, t.app, t.env))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, v := range l.Items {
					value := text(v.Value)
					if v.Secret {
						value = "(secret)"
					}
					rows = append(rows, []string{v.Name, value, when(v.UpdatedAt)})
				}
				table(w, "No variables are set.", []string{"NAME", "VALUE", "CHANGED"}, rows)
			})
		}),
	}
	c.environmentFlags(list)

	set := &cobra.Command{
		Use: "set <name> <value>", Short: "Set a variable that is not secret", Args: cobra.ExactArgs(2),
		RunE: c.onVariable(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			r, err := api.Do[api.VariableChange](client.SetVariable(cmd.Context(), t.project, t.app, t.env, args[0], api.VariableInput{Value: args[1]}))
			if err != nil {
				return err
			}
			return c.changed(r, r.Deploy, "Set "+r.Variable.Name+".")
		}),
	}
	c.environmentFlags(set)

	remove := &cobra.Command{
		Use: "remove <name>", Short: "Remove a variable", Args: cobra.ExactArgs(1),
		RunE: c.onVariable(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			if err := api.Done(client.RemoveVariable(cmd.Context(), t.project, t.app, t.env, args[0])); err != nil {
				return err
			}
			return c.done("Removed %s.", args[0])
		}),
	}
	c.environmentFlags(remove)

	var secret bool
	load := &cobra.Command{
		Use: "import <file>", Short: "Set variables from a .env file, or from stdin with -", Args: cobra.ExactArgs(1),
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			var content []byte
			var err error
			if args[0] == "-" {
				content, err = readAll(c.in)
			} else {
				content, err = readFile(args[0])
			}
			if err != nil {
				return err
			}
			r, err := api.Do[api.VariableImportResult](client.ImportVariables(cmd.Context(), t.project, t.app, t.env,
				api.VariableImport{Content: string(content), Secret: &secret}))
			if err != nil {
				return err
			}
			return c.show(r, func(w io.Writer) {
				say(w, "Imported %d.", r.Imported)
				if r.Deploy != nil {
					say(w, "The app is being deployed again: %s", r.Deploy.Id)
				}
			})
		}),
	}
	c.environmentFlags(load)
	load.Flags().BoolVar(&secret, "secret", false, "store them all as secrets")
	return group("variables", "Manage an app's variables", list, set, remove, load)
}

func (c *command) onVariable(f func(*cobra.Command, *api.Client, target, []string) error) func(*cobra.Command, []string) error {
	return c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
		if _, err := need(args[0], "", "name"); err != nil {
			return err
		}
		return f(cmd, client, t, args)
	})
}

func (c *command) secretsCmd() *cobra.Command {
	var file string
	set := &cobra.Command{
		Use:   "set <name>",
		Short: "Set a secret from stdin, a file or a hidden prompt",
		Long: `Set a secret. Its value comes from stdin, from --file, or from a hidden prompt, and never from the command line,
where other people and the shell's history could see it. One newline at the end is dropped. Nobody can read a secret
back; "berth variables list" shows its name.`,
		Example: `  printf %s "$API_KEY" | berth secrets set API_KEY --project shop --app web --env production`,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 1 {
				return errors.New("give only the secret's name; its value comes from stdin or --file. If you just typed a real secret, change it")
			}
			return cobra.ExactArgs(1)(nil, args)
		},
		RunE: c.onVariable(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			value, err := c.secretFrom(file, "The secret's value")
			if err != nil {
				return err
			}
			r, err := api.Do[api.VariableChange](client.SetSecret(cmd.Context(), t.project, t.app, t.env, args[0], api.VariableInput{Value: value}))
			if err != nil {
				return err
			}
			return c.changed(r, r.Deploy, "Set secret "+r.Variable.Name+".")
		}),
	}
	c.environmentFlags(set)
	set.Flags().StringVar(&file, "file", "", "read the value from this file, or from stdin with -")

	remove := &cobra.Command{
		Use: "remove <name>", Short: "Remove a secret", Args: cobra.ExactArgs(1),
		RunE: c.onVariable(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			if err := api.Done(client.RemoveSecret(cmd.Context(), t.project, t.app, t.env, args[0])); err != nil {
				return err
			}
			return c.done("Removed secret %s.", args[0])
		}),
	}
	c.environmentFlags(remove)
	return group("secrets", "Manage an app's secrets", set, remove)
}

func (c *command) onApp(f func(cmd *cobra.Command, client *api.Client, project, app string, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		project, app, err := c.appName()
		if err != nil {
			return err
		}
		client, err := c.client()
		if err != nil {
			return err
		}
		return f(cmd, client, project, app, args)
	}
}

// googleUser is the user that Artifact Registry expects with a key file in base64.
const googleUser = "_json_key_base64"

func (c *command) registryCmd() *cobra.Command {
	print := func(r api.RegistryCredential) error {
		return c.show(r, func(w io.Writer) {
			if !r.Configured {
				say(w, "No login is saved; only public images can be deployed.")
				return
			}
			expires := ""
			if r.ExpiresAt != nil {
				expires = when(*r.ExpiresAt)
			}
			fields(w, "Registry", text(r.Kind), "Host", text(r.Host), "Username", text(r.Username), "Expires", expires,
				"Changed", whenever(r.UpdatedAt))
		})
	}
	show := &cobra.Command{
		Use: "show", Short: "Show which registry login an app uses", Args: cobra.NoArgs,
		RunE: c.onApp(func(cmd *cobra.Command, client *api.Client, project, app string, _ []string) error {
			r, err := api.Do[api.RegistryCredential](client.GetRegistryCredential(cmd.Context(), project, app))
			if err != nil {
				return err
			}
			return print(r)
		}),
	}
	c.appFlags(show)

	var kind, username, host, region, file string
	var keep bool
	set := &cobra.Command{
		Use: "set", Short: "Save the login for a private registry", Args: cobra.NoArgs,
		Long: `Save the login an app's images are pulled with. The password or token comes from stdin, from --file, or from a
hidden prompt.

For Google Artifact Registry give a service account's JSON key file. The account needs the role
roles/artifactregistry.reader on the one repository, and nothing else.`,
		Example: `  printf %s "$REGISTRY_TOKEN" | berth registry set --kind github --username octocat --project shop --app web
  berth registry set --kind google --host asia-south1-docker.pkg.dev --file key.json --project shop --app web`,
		RunE: c.onApp(func(cmd *cobra.Command, client *api.Client, project, app string, _ []string) error {
			in := api.RegistryCredentialInput{Kind: api.RegistryKind(kind), Username: username}
			if !in.Kind.Valid() {
				return errors.New("--kind must be dockerhub, github, gitlab, ecr or google")
			}
			google := in.Kind == api.Google
			if google && username == "" {
				in.Username = googleUser
			}
			if in.Username == "" {
				return errors.New("--username is required")
			}
			if host != "" {
				in.Host = &host
			}
			if region != "" {
				in.Region = &region
			}
			if !keep {
				secret, err := c.secretFrom(file, "The registry password or token")
				if err != nil {
					return err
				}
				if google && strings.HasPrefix(strings.TrimSpace(secret), "{") {
					secret = base64.StdEncoding.EncodeToString([]byte(secret))
				}
				in.Secret = &secret
			}
			r, err := api.Do[api.RegistryCredential](client.SetRegistryCredential(cmd.Context(), project, app, in))
			if err != nil {
				return err
			}
			return print(r)
		}),
	}
	c.appFlags(set)
	set.Flags().StringVar(&kind, "kind", "", "dockerhub, github, gitlab, ecr or google")
	set.Flags().StringVar(&username, "username", "", "user name, or the access key ID for ecr; not needed for google")
	set.Flags().StringVar(&host, "host", "", "registry host, for ecr and google")
	set.Flags().StringVar(&region, "region", "", "AWS region, for ecr")
	set.Flags().StringVar(&file, "file", "", "read the password or token from this file, or from stdin with -")
	set.Flags().BoolVar(&keep, "keep-secret", false, "change the other settings and keep the saved password or token")
	_ = set.MarkFlagRequired("kind")

	var confirm string
	remove := &cobra.Command{
		Use: "remove", Short: "Forget an app's registry login", Args: cobra.NoArgs,
		RunE: c.onApp(func(cmd *cobra.Command, client *api.Client, project, app string, _ []string) error {
			if err := c.confirm(confirm, app, "App "+app+" will no longer be able to pull private images."); err != nil {
				return err
			}
			if err := api.Done(client.DeleteRegistryCredential(cmd.Context(), project, app, &api.DeleteRegistryCredentialParams{Confirm: app})); err != nil {
				return err
			}
			return c.done("Removed the registry login of %s.", app)
		}),
	}
	c.appFlags(remove)
	remove.Flags().StringVar(&confirm, "confirm", "", "the app's name, to remove without a question")

	test := &cobra.Command{
		Use: "test <image>", Short: "Check that the saved login can pull an image", Args: cobra.ExactArgs(1),
		RunE: c.onApp(func(cmd *cobra.Command, client *api.Client, project, app string, args []string) error {
			r, err := api.Do[api.RegistryTestResult](client.TestRegistryCredential(cmd.Context(), project, app, api.RegistryTestInput{Image: args[0]}))
			if err != nil {
				return err
			}
			if !r.Ok {
				return errors.New(r.Message)
			}
			return c.show(r, func(w io.Writer) { fields(w, "Result", r.Message, "Digest", text(r.Digest)) })
		}),
	}
	c.appFlags(test)
	return group("registry", "Manage an app's registry login", show, set, remove, test)
}
