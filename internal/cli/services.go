package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

var serviceTitles = map[api.ServiceName]string{api.Database: "Postgres", api.Redis: "Redis", api.Rabbitmq: "RabbitMQ"}

var serviceStates = map[api.ServiceState]string{
	api.ServiceStateStarting: "switching on",
	api.ServiceStateChanging: "changing the password",
	api.ServiceStateStopping: "switching off",
	api.ServiceStateDeleting: "deleting the data",
	api.ServiceStateFailed:   "needs attention",
}

var diskStates = map[api.DatabaseDiskState]string{
	api.DatabaseDiskStateReadOnly: "read-only because its disk is full",
	api.DatabaseDiskStatePaused:   "paused because its disk is full",
	api.DatabaseDiskStateWaking:   "waking up",
}

// serviceTarget is one service of a project in one environment.
type serviceTarget struct {
	project string
	env     api.EnvironmentName
	name    api.ServiceName
}

func (t serviceTarget) title() string { return first(serviceTitles[t.name], string(t.name)) }

func (c *command) servicesCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "Show a project's Postgres, Redis and RabbitMQ in one environment", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			project, env, err := c.environmentTarget()
			if err != nil {
				return err
			}
			client, err := c.client()
			if err != nil {
				return err
			}
			l, err := api.Do[api.ServiceList](client.ListServices(cmd.Context(), project, env))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, s := range l.Items {
					rows = append(rows, []string{string(s.Name), serviceState(s), serviceSize(s), strings.Join(s.Variables, ", ")})
				}
				table(w, "This environment has no services.", []string{"SERVICE", "STATE", "SIZE", "VARIABLES"}, rows)
				for _, s := range l.Items {
					if d := diskHelp(s); d != "" {
						say(w, "\n%s: %s", s.Name, d)
					}
					if p := text(s.Problem); p != "" {
						say(w, "\n%s: the last change did not finish. %s", s.Name, oneLine(p))
					}
				}
			})
		},
	}
	c.serviceFlags(list)

	on := &cobra.Command{
		Use: "on <database|redis|rabbitmq>", Short: "Switch a service on for every app of the project", Args: cobra.ExactArgs(1),
		Long: `Switch Postgres (database), Redis or RabbitMQ on for every app of the project in one environment. The live apps
restart with the connection details in their environment variables; "berth services list" shows the names. Switching
Postgres on again brings back the data it had, with a new password. Postgres and RabbitMQ need a yearly plan: see
"berth plan".`,
		Example: `  berth services on database --project shop --env staging`,
		RunE: c.onService(func(cmd *cobra.Command, client *api.Client, t serviceTarget) error {
			return c.changeService(cmd.Context(), client.SwitchOnService, t, "Switching on")
		}),
	}
	c.serviceFlags(on)

	var confirmOff string
	off := &cobra.Command{
		Use: "off <database|redis|rabbitmq>", Short: "Switch a service off for every app of the project", Args: cobra.ExactArgs(1),
		Long: `Switch Postgres (database), Redis or RabbitMQ off in one environment. The live apps restart without the connection
details. Postgres keeps its data until you switch it on again. What Redis or RabbitMQ held is lost.`,
		RunE: c.onService(func(cmd *cobra.Command, client *api.Client, t serviceTarget) error {
			lost := "Its data is kept."
			if t.name != api.Database {
				lost = "Everything it holds is lost."
			}
			if err := c.confirm(confirmOff, string(t.name), fmt.Sprintf("Every app of %s in %s restarts and can no longer use %s. %s",
				t.project, t.env, t.title(), lost)); err != nil {
				return err
			}
			return c.changeService(cmd.Context(), client.SwitchOffService, t, "Switching off")
		}),
	}
	c.serviceFlags(off)
	off.Flags().StringVar(&confirmOff, "confirm", "", "the service's name again, to switch it off without a question")

	password := &cobra.Command{
		Use: "change-password <database|redis|rabbitmq>", Short: "Give a service a new password", Args: cobra.ExactArgs(1),
		Long: `Give Postgres (database), Redis or RabbitMQ a new password. Berth makes it, gives it to the apps and never shows
it. The live apps restart, and may fail to connect for about a minute. Redis and RabbitMQ restart too, and start empty.`,
		RunE: c.onService(func(cmd *cobra.Command, client *api.Client, t serviceTarget) error {
			return c.changeService(cmd.Context(), client.ChangeServicePassword, t, "Changing the password of")
		}),
	}
	c.serviceFlags(password)

	var confirmDelete string
	remove := &cobra.Command{
		Use: "delete-data database", Short: "Delete the data that a switched-off Postgres kept", Args: cobra.ExactArgs(1),
		Long: `Delete every table and row that Postgres kept in one environment. This cannot be undone. Switch Postgres off first.`,
		RunE: c.onService(func(cmd *cobra.Command, client *api.Client, t serviceTarget) error {
			if err := c.confirm(confirmDelete, t.project, fmt.Sprintf("This deletes every table and row in the %s database of project %s. It cannot be undone.",
				t.env, t.project)); err != nil {
				return err
			}
			return c.changeService(cmd.Context(), func(ctx context.Context, p api.ProjectPath, e api.EnvironmentPath, s api.ServicePath, _ ...api.RequestEditorFn) (*http.Response, error) {
				return client.DeleteServiceData(ctx, p, e, s, &api.DeleteServiceDataParams{Confirm: t.project})
			}, t, "Deleting the data of")
		}),
	}
	c.serviceFlags(remove)
	remove.Flags().StringVar(&confirmDelete, "confirm", "", "the project's name, to delete without a question")

	wake := &cobra.Command{
		Use: "wake database", Short: "Start a Postgres that was paused because its disk is full", Args: cobra.ExactArgs(1),
		Long: `Start a Postgres that Berth paused because its disk is full. It runs for an hour, read-only, so that you can delete
data or make a copy. It keeps running once it takes less than its disk; otherwise it is paused again.`,
		RunE: c.onService(func(cmd *cobra.Command, client *api.Client, t serviceTarget) error {
			return c.changeService(cmd.Context(), client.WakeDatabase, t, "Waking")
		}),
	}
	c.serviceFlags(wake)
	return group("services", "Manage a project's Postgres, Redis and RabbitMQ", list, on, off, wake, password, remove)
}

func (c *command) serviceFlags(cmd *cobra.Command) {
	c.projectFlag(cmd)
	c.environmentFlag(cmd)
}

// onService runs f on the service named by the argument.
func (c *command) onService(f func(*cobra.Command, *api.Client, serviceTarget) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		name := api.ServiceName(args[0])
		if !name.Valid() {
			return fmt.Errorf("the service must be database, redis or rabbitmq, not %q", args[0])
		}
		project, env, err := c.environmentTarget()
		if err != nil {
			return err
		}
		client, err := c.client()
		if err != nil {
			return err
		}
		return f(cmd, client, serviceTarget{project, env, name})
	}
}

type serviceCall func(context.Context, api.ProjectPath, api.EnvironmentPath, api.ServicePath, ...api.RequestEditorFn) (*http.Response, error)

// changeService starts a change, which the API finishes in the background.
func (c *command) changeService(ctx context.Context, call serviceCall, t serviceTarget, doing string) error {
	s, err := api.Do[api.Service](call(ctx, t.project, t.env, t.name))
	if err != nil {
		return err
	}
	return c.show(s, func(w io.Writer) {
		say(w, "%s %s in %s. See how far it is with: berth services list --project %s --env %s", doing, t.title(), t.env, t.project, t.env)
	})
}

func serviceState(s api.Service) string {
	state := first(serviceStates[s.State], string(s.State))
	switch {
	case s.State == api.ServiceStateOff && s.HasKeptData:
		state += ", data kept"
		if s.Database != nil && s.Database.KeptUntil != nil {
			state += " until " + s.Database.KeptUntil.Local().Format("2006-01-02") + " at least"
		}
	case s.Enabled && s.Database != nil && diskStates[diskOf(s).State] != "":
		state += ", " + diskStates[diskOf(s).State]
	case s.Enabled && s.Database != nil && s.Database.SizeState == api.DatabaseSizeStatePaused:
		state += ", paused while the apps are stopped"
	}
	if !s.Enabled && s.Database != nil && s.Database.NeedsPlan {
		state += ", needs a yearly plan"
	}
	if !s.Enabled && s.Rabbitmq != nil && !s.Rabbitmq.InPlan {
		// A plan bought before RabbitMQ was part of it gets it when it is renewed.
		state += ", not in the project's plan"
	}
	return state
}

// serviceSize never shows an unknown size as 0.
func serviceSize(s api.Service) string {
	switch {
	case s.Redis != nil:
		return "up to " + figure(s.Redis.MemoryLimitBytes, api.MetricChartUnitBytes)
	case s.Rabbitmq != nil:
		return "up to " + figure(s.Rabbitmq.MemoryLimitBytes, api.MetricChartUnitBytes)
	case s.Database == nil || (!s.Enabled && !s.HasKeptData):
		return "-"
	case s.Database.SizeState == api.DatabaseSizeStatePaused:
		return "not read while paused, of " + figure(s.Database.SizeLimitBytes, api.MetricChartUnitBytes)
	case s.Database.SizeBytes == nil:
		return "not known, of " + figure(s.Database.SizeLimitBytes, api.MetricChartUnitBytes)
	}
	size := figure(*s.Database.SizeBytes, api.MetricChartUnitBytes) + " of " + figure(s.Database.SizeLimitBytes, api.MetricChartUnitBytes)
	switch s.Database.SizeState {
	case api.DatabaseSizeStateNearLimit:
		size += ", over 80% of the plan"
	case api.DatabaseSizeStateOverLimit:
		size += ", over the plan"
	}
	return size
}

func diskOf(s api.Service) api.DatabaseDisk {
	if s.Database == nil || s.Database.Disk == nil {
		return api.DatabaseDisk{}
	}
	return *s.Database.Disk
}

// diskHelp says how full a database's disk is, once that matters, and what to do.
func diskHelp(s api.Service) string {
	d := diskOf(s)
	used := "its data and log fill the disk of " + figure(d.LimitBytes, api.MetricChartUnitBytes)
	if d.UsedBytes != nil {
		used = "its data and log take " + figure(*d.UsedBytes, api.MetricChartUnitBytes) + " of a disk of " + figure(d.LimitBytes, api.MetricChartUnitBytes)
	}
	switch d.State {
	case api.DatabaseDiskStateNearLimit:
		return used + ". At 100% it becomes read-only. Delete what you do not need."
	case api.DatabaseDiskStateReadOnly:
		return used + ". To delete data, first run on its own: SET default_transaction_read_only = off;"
	case api.DatabaseDiskStatePaused:
		return used + ". Start it for an hour, to delete data or make a copy, with: berth services wake database"
	}
	return ""
}
