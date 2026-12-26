package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

var creditKinds = map[api.CreditEntryKind]string{
	api.CreditEntryKindTopUp:          "credit added",
	api.CreditEntryKindUsage:          "apps that ran",
	api.CreditEntryKindRefund:         "paid back",
	api.CreditEntryKindRefundReturned: "a refund that did not go through",
	api.CreditEntryKindCorrection:     "corrected by Goclever",
}

func (c *command) creditCmd() *cobra.Command {
	show := &cobra.Command{
		Use: "show", Short: "Show a project's credit, its monthly limit and what this month costs", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			cr, err := api.Do[api.Credit](client.GetCredit(cmd.Context(), project))
			if err != nil {
				return err
			}
			return c.show(cr, func(w io.Writer) { printCredit(w, cr) })
		}),
	}
	c.projectFlag(show)

	var month string
	statement := &cobra.Command{
		Use: "statement", Short: "Show one month's credit and what ran", Args: cobra.NoArgs,
		Long: `Show what was added to a project's credit and taken from it in one calendar month, in India time, and which apps ran.
An hour is added when it ends.`,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			params := &api.GetCreditStatementParams{}
			if month != "" {
				params.Month = &month
			}
			s, err := api.Do[api.CreditStatement](client.GetCreditStatement(cmd.Context(), project, params))
			if err != nil {
				return err
			}
			return c.show(s, func(w io.Writer) { printStatement(w, s) })
		}),
	}
	c.projectFlag(statement)
	statement.Flags().StringVar(&month, "month", "", "the month, such as 2026-12 (default: this month)")

	limit := &cobra.Command{
		Use: "set-limit <rupees>", Short: "Set the most a project may use of its credit in a month", Args: cobra.ExactArgs(1),
		Long: `Set the most a project may use of its credit in a calendar month, in whole rupees. The apps stop within minutes of
reaching it, and start again when you raise it or on the 1st. It is needed before the first deploy on credit.`,
		Example: `  berth credit set-limit 1000 --project shop`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				paise, err := toPaise(args[0])
				if err != nil {
					return err
				}
				cr, err := api.Do[api.Credit](client.SetMonthlyLimit(cmd.Context(), project, api.MonthlyLimitInput{MonthlyLimitPaise: paise}))
				if err != nil {
					return err
				}
				return c.show(cr, func(w io.Writer) {
					say(w, "%s may use up to %s of its credit in a month. This month it used %s.", project, rupees(paise), rupees(cr.SpentPaise))
				})
			})(cmd, nil)
		},
	}
	c.projectFlag(limit)

	var p paying
	add := &cobra.Command{
		Use: "add <rupees>", Short: "Open the payment page to add credit", Args: cobra.ExactArgs(1),
		Long: `Open the payment company's page in your browser to add credit, in whole rupees. Card and bank details are entered there
and never reach berth or Deployer. The credit is added once the payment is confirmed, which can be a minute later, and
starts apps that had stopped for want of it.

With --output json, berth opens nothing and prints the page's address and the fields to post to it.`,
		Example: `  berth credit add 500 --project shop`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				paise, err := toPaise(args[0])
				if err != nil {
					return err
				}
				phone, err := p.number(c)
				if err != nil {
					return err
				}
				page, err := api.Do[api.PaymentPage](client.CreateTopUp(cmd.Context(), project, api.TopUpInput{AmountPaise: paise, Phone: phone}))
				if err != nil {
					return err
				}
				return c.openPayment(cmd.Context(), page, p, "The payment page is open. Once you have paid, see the credit with: berth credit show --project "+project)
			})(cmd, nil)
		},
	}
	c.projectFlag(add)
	p.flags(add)
	return group("credit", "Manage a project's pay-as-you-go credit", show, statement, limit, add)
}

func printCredit(w io.Writer, cr api.Credit) {
	if cr.HasPlan {
		fields(w, "Credit left", rupees(cr.BalancePaise))
		say(w, "\nThe yearly plan covers this project, so nothing is charged by the hour. The credit is used only when the plan ends.")
		return
	}
	limit, lasts := "not set; needed before the first deploy on credit", ""
	if cr.MonthlyLimitPaise != nil {
		limit = rupees(*cr.MonthlyLimitPaise)
	}
	if cr.LastsUntil != nil {
		lasts = "about " + when(*cr.LastsUntil)
	}
	fields(w, "Credit left", rupees(cr.BalancePaise), "Used this month", rupees(cr.SpentPaise),
		"This month at today's pace", rupees(cr.ForecastPaise), "Monthly limit", limit, "Credit lasts until", lasts,
		"Price", fmt.Sprintf("%s an hour for each copy, for every %s or %s of memory", rupees(int64(cr.Rate.PaisePerHour)),
			vcpu(cr.Rate.UnitCpuMillis), megabytes(cr.Rate.UnitMemoryMb)))
	if s := cr.Stopped; s != nil {
		why := map[api.CreditStopReason]string{
			api.NoCredit:     "the credit is used up",
			api.MonthlyLimit: "the monthly limit is reached",
		}[s.Reason]
		say(w, "\nThe apps are stopped since %s: %s.", when(s.Since), first(why, string(s.Reason)))
		if s.DataKeptUntil != nil {
			say(w, "The data is kept until %s at least, and may be deleted afterwards.", when(*s.DataKeptUntil))
		}
	} else if cr.MonthlyLimitPaise != nil && cr.ForecastPaise > *cr.MonthlyLimitPaise {
		say(w, "\nAt today's pace the monthly limit stops the apps before the month ends.")
	}
	if cr.ClusterFull {
		say(w, "\nThe cluster is full at the moment. A new app or another copy may not start until there is more room.")
	}
}

func printStatement(w io.Writer, s api.CreditStatement) {
	rows := [][]string{{"at the end", "credit left", rupees(s.ClosingPaise), ""}}
	for _, e := range s.Entries {
		rows = append(rows, []string{e.At.In(india).Format("2006-01-02"), first(creditKinds[e.Kind], string(e.Kind)), rupees(e.AmountPaise), oneLine(text(e.Note))})
	}
	rows = append(rows, []string{"at the start", "credit left", rupees(s.OpeningPaise), ""})
	table(w, "", []string{s.Month, "WHAT", "AMOUNT", "NOTE"}, rows)

	usage := [][]string{}
	for _, u := range s.Usage {
		usage = append(usage, []string{u.Day.Format("2006-01-02"), u.App, string(u.Environment), number(float64(u.UnitMinutes) / 60)})
	}
	if len(usage) > 0 {
		say(w, "")
		table(w, "", []string{"DAY", "APP", "ENVIRONMENT", "HOURS"}, usage)
		say(w, "\nA copy that needs two units for an hour counts as two hours.")
	}
}
