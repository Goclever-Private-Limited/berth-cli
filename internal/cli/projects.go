package cli

import (
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

func group(use, short string, subs ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{Use: use, Short: short, Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() }}
	cmd.AddCommand(subs...)
	return cmd
}

func (c *command) regionsCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List the regions, and whether a new project can go there", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := c.client()
			if err != nil {
				return err
			}
			l, err := api.Do[api.RegionList](client.ListRegions(cmd.Context()))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, r := range l.Items {
					rows = append(rows, []string{r.Id, r.Name, regionState(r), text(r.AppsDomain)})
				}
				table(w, "There are no regions.", []string{"REGION", "NAME", "NEW PROJECTS", "ADDRESSES END IN"}, rows)
			})
		},
	}
	return group("regions", "See where a project can run", list)
}

// regionState says whether a region takes a new project, and why not.
func regionState(r api.Region) string {
	switch {
	case r.Open:
		return "yes"
	case r.ClosedBecause == nil:
		return "no"
	case *r.ClosedBecause == api.Full:
		return "no: no room now"
	case *r.ClosedBecause == api.NotAnswering:
		return "no: not available now"
	default:
		return "no: " + string(*r.ClosedBecause)
	}
}

func (c *command) searchCmd() *cobra.Command {
	return &cobra.Command{
		Use: "search <text>", Short: "Find your projects and apps by name", Args: cobra.ExactArgs(1),
		Long:    `Find the projects and apps whose names hold the text, among the projects you are in. At most 10 of each are shown.`,
		Example: `  berth search web`,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := c.client()
			if err != nil {
				return err
			}
			found, err := api.Do[api.SearchResults](client.SearchMine(cmd.Context(), &api.SearchMineParams{Q: args[0]}))
			if err != nil {
				return err
			}
			return c.show(found, func(w io.Writer) {
				rows := [][]string{}
				for _, p := range found.Projects {
					rows = append(rows, []string{"project", p.Name, "", oneLine(p.DisplayName)})
				}
				for _, a := range found.Apps {
					rows = append(rows, []string{"app", a.Project, a.Name, oneLine(a.ProjectDisplayName)})
				}
				table(w, "Nothing found.", []string{"KIND", "PROJECT", "APP", "PROJECT SHOWN AS"}, rows)
			})
		},
	}
}

func (c *command) projectsCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List your projects", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := c.client()
			if err != nil {
				return err
			}
			l, err := api.Do[api.ProjectList](client.ListProjects(cmd.Context()))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, p := range l.Items {
					rows = append(rows, []string{p.Name, p.DisplayName, string(p.Role), text(p.Region), when(p.CreatedAt), status(p.Suspended)})
				}
				table(w, "You have no projects.", []string{"NAME", "DISPLAY NAME", "ROLE", "REGION", "CREATED", "STATUS"}, rows)
			})
		},
	}

	var displayName, region string
	create := &cobra.Command{
		Use: "create <name>", Short: "Create a project", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := c.client()
			if err != nil {
				return err
			}
			in := api.CreateProject{Name: args[0], DisplayName: first(displayName, args[0])}
			if region != "" {
				in.Region = &region
			}
			p, err := api.Do[api.Project](client.CreateProject(cmd.Context(), in))
			if err != nil {
				return err
			}
			return c.show(p, func(w io.Writer) {
				if p.RegionName == nil {
					say(w, "Created project %s.", p.Name)
					return
				}
				say(w, "Created project %s in %s.", p.Name, *p.RegionName)
			})
		},
	}
	create.Flags().StringVar(&displayName, "display-name", "", "name shown to people (default: the project's name)")
	create.Flags().StringVar(&region, "region", "",
		"where the project runs, from berth regions list; it cannot change later (needed only when there are several)")

	show := &cobra.Command{
		Use: "show [name]", Short: "Show a project and what you may do in it", Args: cobra.MaximumNArgs(1),
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, name string) error {
			p, err := api.Do[api.Project](client.GetProject(cmd.Context(), name))
			if err != nil {
				return err
			}
			return c.show(p, func(w io.Writer) {
				may := []string{}
				for _, x := range p.Permissions {
					may = append(may, string(x))
				}
				fields(w, "Name", p.Name, "Display name", p.DisplayName, "Your role", text(p.Role), "Region", text(p.RegionName), "Created", when(p.CreatedAt),
					"Status", status(p.Suspended),
					"You may", strings.Join(may, ", "))
			})
		}),
	}
	c.projectFlag(show)

	var newName string
	update := &cobra.Command{
		Use: "update [name]", Short: "Change a project's display name", Args: cobra.MaximumNArgs(1),
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, name string) error {
			p, err := api.Do[api.Project](client.UpdateProject(cmd.Context(), name, api.UpdateProject{DisplayName: newName}))
			if err != nil {
				return err
			}
			return c.show(p, func(w io.Writer) { say(w, "Project %s is now shown as %s.", p.Name, p.DisplayName) })
		}),
	}
	c.projectFlag(update)
	update.Flags().StringVar(&newName, "display-name", "", "the new name shown to people")
	_ = update.MarkFlagRequired("display-name")

	var confirm string
	remove := &cobra.Command{
		Use: "delete <name>", Short: "Delete a project with all its apps", Args: cobra.ExactArgs(1),
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, name string) error {
			if err := c.confirm(confirm, name, "This stops and deletes every app in project "+name+", in both environments."); err != nil {
				return err
			}
			if err := api.Done(client.DeleteProject(cmd.Context(), name, &api.DeleteProjectParams{Confirm: name})); err != nil {
				return err
			}
			return c.done("Deleted project %s.", name)
		}),
	}
	remove.Flags().StringVar(&confirm, "confirm", "", "the project's name again, to delete without a question")

	leave := &cobra.Command{
		Use: "leave <name>", Short: "Leave a project", Args: cobra.ExactArgs(1),
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, name string) error {
			if err := api.Done(client.LeaveProject(cmd.Context(), name)); err != nil {
				return err
			}
			return c.done("You left project %s.", name)
		}),
	}
	return group("projects", "Create and manage projects", list, create, show, update, remove, leave)
}

// status says whether a project works, and why it was suspended when it does not.
func status(s *api.Suspension) string {
	if s == nil {
		return "active"
	}
	return "suspended since " + when(s.Since) + ": " + oneLine(s.Reason)
}

// onProject runs f on the project named by the argument, or by --project.
func (c *command) onProject(f func(*cobra.Command, *api.Client, string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) == 1 {
			c.project = args[0]
		}
		name, err := c.projectName()
		if err != nil {
			return err
		}
		client, err := c.client()
		if err != nil {
			return err
		}
		return f(cmd, client, name)
	}
}

func (c *command) environmentsCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List a project's environments", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				l, err := api.Do[api.EnvironmentList](client.ListEnvironments(cmd.Context(), project))
				if err != nil {
					return err
				}
				return c.show(l, func(w io.Writer) {
					for _, e := range l.Items {
						say(w, "%s", e.Name)
					}
				})
			})(cmd, nil)
		},
	}
	c.projectFlag(list)
	show := &cobra.Command{
		Use: "show <environment>", Short: "Show one environment", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := environment(args[0])
			if err != nil {
				return err
			}
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				e, err := api.Do[api.Environment](client.GetEnvironment(cmd.Context(), project, env))
				if err != nil {
					return err
				}
				return c.show(e, func(w io.Writer) { fields(w, "Name", string(e.Name), "Project", project) })
			})(cmd, nil)
		},
	}
	c.projectFlag(show)
	return group("environments", "See a project's environments", list, show)
}

func (c *command) appsCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List a project's apps and their addresses", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			l, err := api.Do[api.AppList](client.ListApps(cmd.Context(), project))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, a := range l.Items {
					rows = append(rows, []string{a.Name, a.Addresses.Staging, a.Addresses.Production})
				}
				table(w, "The project has no apps.", []string{"NAME", "STAGING", "PRODUCTION"}, rows)
			})
		}),
	}
	c.projectFlag(list)

	create := &cobra.Command{
		Use: "create <name>", Short: "Create an app", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				a, err := api.Do[api.App](client.CreateApp(cmd.Context(), project, api.CreateApp{Name: args[0]}))
				if err != nil {
					return err
				}
				return c.show(a, func(w io.Writer) {
					say(w, "Created app %s.", a.Name)
					fields(w, "Staging", a.Addresses.Staging, "Production", a.Addresses.Production)
				})
			})(cmd, nil)
		},
	}
	c.projectFlag(create)

	var confirm string
	remove := &cobra.Command{
		Use: "delete <name>", Short: "Delete an app from both environments", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c.app = args[0]
			project, app, err := c.appName()
			if err != nil {
				return err
			}
			client, err := c.client()
			if err != nil {
				return err
			}
			if err := c.confirm(confirm, app, "This stops and deletes app "+app+" in both environments."); err != nil {
				return err
			}
			if err := api.Done(client.DeleteApp(cmd.Context(), project, app, &api.DeleteAppParams{Confirm: app})); err != nil {
				return err
			}
			return c.done("Deleted app %s.", app)
		},
	}
	c.projectFlag(remove)
	remove.Flags().StringVar(&confirm, "confirm", "", "the app's name again, to delete without a question")
	return group("apps", "Create and manage apps", list, create, remove)
}
