package cli

import (
	"errors"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

func (c *command) scalingCmd() *cobra.Command {
	show := &cobra.Command{
		Use: "show", Short: "Show how many copies of an app may run in production", Args: cobra.NoArgs,
		RunE: c.onApp(func(cmd *cobra.Command, client *api.Client, project, app string, _ []string) error {
			s, err := api.Do[api.Scaling](client.GetScaling(cmd.Context(), project, app))
			if err != nil {
				return err
			}
			return c.show(s, func(w io.Writer) { printScaling(w, s) })
		}),
	}
	c.appFlags(show)

	var lowest, highest int
	set := &cobra.Command{
		Use: "set", Short: "Set how many copies of an app may run in production", Args: cobra.NoArgs,
		Long: `Set the minimum and maximum number of copies in production, from 1 to 4. The app runs the minimum at rest and adds copies
up to the maximum while its CPU is busy. It works within a minute, restarts nothing, and releases keep it.

All apps of a project share its plan, so the maximum must fit beside the other apps; "berth scaling show" says what fits.
What you leave out stays as it is. Staging always runs one copy.`,
		Example: `  berth scaling set --max 3 --project shop --app web`,
		RunE: c.onApp(func(cmd *cobra.Command, client *api.Client, project, app string, _ []string) error {
			given := cmd.Flags().Changed
			if !given("min") && !given("max") {
				return errors.New("say what to set: --min, --max or both")
			}
			in := api.ScalingInput{MinCopies: lowest, MaxCopies: highest}
			if !given("min") || !given("max") {
				now, err := api.Do[api.Scaling](client.GetScaling(cmd.Context(), project, app))
				if err != nil {
					return err
				}
				if !given("min") {
					in.MinCopies = now.MinCopies
				}
				if !given("max") {
					if now.MaxCopies == nil {
						return errors.New("the app has no maximum yet, so give --max too")
					}
					in.MaxCopies = *now.MaxCopies
				}
			}
			s, err := api.Do[api.Scaling](client.SetScaling(cmd.Context(), project, app, in))
			if err != nil {
				return err
			}
			return c.show(s, func(w io.Writer) { printScaling(w, s) })
		}),
	}
	c.appFlags(set)
	set.Flags().IntVar(&lowest, "min", 0, "copies at rest")
	set.Flags().IntVar(&highest, "max", 0, "most copies under load")
	return group("scaling", "Manage how an app grows under load in production", show, set)
}

func printScaling(w io.Writer, s api.Scaling) {
	highest, price := "set by the first production deploy", ""
	if s.MaxCopies != nil {
		highest = strconv.Itoa(*s.MaxCopies)
		if !s.Chosen {
			highest += ", set again by each production deploy until you choose one"
		}
	}
	if s.PaisePerHour != nil {
		price = rupees(*s.PaisePerHour) + " an hour for each copy"
	}
	fits := strconv.Itoa(s.MostCopies)
	if s.MostCopies == 0 {
		fits = "none; the project's other apps use the whole plan"
	}
	fields(w, "Copies at rest", strconv.Itoa(s.MinCopies), "Most copies under load", highest, "Most that fit the plan", fits,
		"Price", price, "Database connections", strconv.Itoa(s.DatabaseConnections)+" for all copies together")
}
