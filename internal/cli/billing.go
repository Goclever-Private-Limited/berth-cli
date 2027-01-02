package cli

import (
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

var orderStates = map[api.OrderState]string{
	api.OrderStateCreated:            "not paid",
	api.OrderStateWaitingForCapacity: "paid, waiting for room",
	api.OrderStateScheduled:          "paid, starts when the plan before it ends",
}

var refundStates = map[api.RefundState]string{
	api.RefundStatePending:   "on its way back",
	api.RefundStateSucceeded: "refunded",
	api.RefundStateFailed:    "refund delayed, Goclever is looking into it",
}

func (c *command) billingCmd() *cobra.Command {
	return &cobra.Command{
		Use: "billing", Short: "Show this month's spend of all the projects whose billing you manage", Args: cobra.NoArgs,
		Long: `Show where the money of your projects stands this month, in India time: one line for each project whose billing you
manage, as its owner or admin. The projects that are stopped, near their monthly limit or low on credit come first.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := c.client()
			if err != nil {
				return err
			}
			b, err := api.Do[api.BillingSummary](client.GetMyBilling(cmd.Context()))
			if err != nil {
				return err
			}
			return c.show(b, func(w io.Writer) { printBilling(w, b.Projects) })
		},
	}
}

func printBilling(w io.Writer, lines []api.ProjectBilling) {
	rank := func(l api.ProjectBilling) int {
		switch {
		case l.Stopped != nil:
			return 0
		case l.NearLimit || l.LowCredit:
			return 1
		}
		return 2
	}
	lines = slices.Clone(lines)
	slices.SortStableFunc(lines, func(a, b api.ProjectBilling) int { return rank(a) - rank(b) })

	var spent int64
	rows := [][]string{}
	for _, l := range lines {
		spent += l.SpentPaise
		plan := "pay as you go"
		if l.HasPlan {
			plan = first(text(l.PlanName), "yearly") + " plan"
			if l.PlanEndsAt != nil {
				plan += " until " + l.PlanEndsAt.In(india).Format("2006-01-02")
			}
		}
		limit := "not set"
		if l.MonthlyLimitPaise != nil {
			limit = rupees(*l.MonthlyLimitPaise)
		}
		rows = append(rows, []string{l.Project, billingState(l), plan, rupees(l.SpentPaise), limit, rupees(l.ForecastPaise), rupees(l.BalancePaise)})
	}
	table(w, "You manage the billing of no project. The owners and admins of a project do.",
		[]string{"PROJECT", "STATE", "PLAN", "USED THIS MONTH", "LIMIT", "AT TODAY'S PACE", "CREDIT LEFT"}, rows)
	if len(rows) > 0 {
		say(w, "\nUsed this month, in India time: %s.", rupees(spent))
	}
}

// billingState says what to look at in one project's money.
func billingState(l api.ProjectBilling) string {
	if s := l.Stopped; s != nil {
		if s.Reason == api.NoCredit {
			return "stopped: no credit left"
		}
		return "stopped: monthly limit reached"
	}
	warnings := []string{}
	if l.NearLimit {
		warnings = append(warnings, "near the monthly limit")
	}
	if l.LowCredit {
		warnings = append(warnings, "credit is low")
	}
	return first(strings.Join(warnings, ", "), "in order")
}

func (c *command) planCmd() *cobra.Command {
	return &cobra.Command{
		Use: "plan", Short: "Show the yearly plan on sale: what it includes and its prices", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := c.anonymous()
			if err != nil {
				return err
			}
			p, err := api.Do[api.Plan](client.GetPlan(cmd.Context()))
			if err != nil {
				return err
			}
			return c.show(p, func(w io.Writer) {
				services := []string{}
				for _, s := range p.Services {
					services = append(services, first(serviceTitles[s], string(s)))
				}
				fields(w, "Plan", p.Name, "Includes", strings.Join(services, ", "))
				limits := [][]string{}
				for _, l := range []struct {
					name string
					api.PlanLimits
				}{{"production", p.Production}, {"staging", p.Staging}} {
					limits = append(limits, []string{l.name, vcpu(l.CpuMillis), megabytes(l.MemoryMb), megabytes(l.DatabaseMb), strconv.Itoa(l.DatabaseConnections)})
				}
				say(w, "")
				table(w, "", []string{"ALL APPS TOGETHER", "CPU", "MEMORY", "DATABASE", "CONNECTIONS"}, limits)
				prices := [][]string{}
				for _, x := range p.Prices {
					prices = append(prices, []string{years(x.Years), rupees(x.ListPaise), discount(x), tax(x), rupees(x.TotalPaise)})
				}
				say(w, "")
				table(w, "The plan is not on sale.", []string{"LENGTH", "LIST PRICE", "DISCOUNT", "GST", "TOTAL"}, prices)
			})
		},
	}
}

func (c *command) ordersCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List a project's orders and invoices, newest first", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			l, err := api.Do[api.OrderList](client.ListOrders(cmd.Context(), project))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, o := range l.Items {
					invoice := "-"
					if o.Invoice != nil {
						invoice = o.Invoice.Number
					}
					rows = append(rows, []string{o.Id.String(), years(o.Price.Years), orderState(o), whenever(o.StartsAt), whenever(o.EndsAt), invoice, rupees(o.Price.TotalPaise)})
				}
				table(w, "No orders yet. See what is on sale with: berth plan", []string{"ID", "LENGTH", "STATE", "STARTS", "ENDS", "INVOICE", "TOTAL"}, rows)
				for _, o := range l.Items {
					printOrderNotes(w, o)
				}
			})
		}),
	}
	c.projectFlag(list)

	var length int
	var invoiceTo string
	create := &cobra.Command{
		Use: "create", Short: "Order the yearly plan, or renew it", Args: cobra.NoArgs,
		Long: `Order the yearly plan at today's price, or renew it. A renewal starts when the plan before it ends, so renewing early
loses nothing. Nothing is charged until you pay with "berth orders pay".`,
		Example: `  berth orders create --years 1 --invoice-to "Acme Pvt Ltd" --project shop`,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			p, err := api.Do[api.Plan](client.GetPlan(cmd.Context()))
			if err != nil {
				return err
			}
			i := slices.IndexFunc(p.Prices, func(x api.PlanPrice) bool { return x.Years == length })
			if i < 0 {
				return fmt.Errorf("the plan is not sold for %s; see \"berth plan\"", years(length))
			}
			o, err := api.Do[api.Order](client.CreateOrder(cmd.Context(), project, api.CreateOrder{PriceId: p.Prices[i].Id, BillingName: invoiceTo}))
			if err != nil {
				return err
			}
			return c.show(o, func(w io.Writer) {
				say(w, "Ordered the %s plan for %s: %s. Nothing is charged yet. Pay with: berth orders pay %s --project %s",
					o.PlanName, years(o.Price.Years), rupees(o.Price.TotalPaise), o.Id, project)
			})
		}),
	}
	c.projectFlag(create)
	create.Flags().IntVar(&length, "years", 0, "how many years; \"berth plan\" shows what is sold")
	create.Flags().StringVar(&invoiceTo, "invoice-to", "", "the name on the invoice: your company, or your own")
	_ = create.MarkFlagRequired("years")
	_ = create.MarkFlagRequired("invoice-to")

	var p paying
	var acceptDelay bool
	pay := &cobra.Command{
		Use: "pay <order ID>", Short: "Open the payment page for an order", Args: cobra.ExactArgs(1),
		Long: `Open the payment company's page for an order in your browser. Card and bank details are entered there and never reach
berth or Berth. The plan starts once the payment is confirmed, which can be a minute later.

While the cluster is full the plan starts later, and --accept-delay says that you know. Its time counts from the day it
starts, and the money goes back by itself when there is no room within 7 days.

With --output json, berth opens nothing and prints the page's address and the fields to post to it.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := parseID(args[0], "an order")
				if err != nil {
					return err
				}
				phone, err := p.number(c)
				if err != nil {
					return err
				}
				in := api.PayOrder{Phone: phone}
				if acceptDelay {
					in.AcceptDelay = &acceptDelay
				}
				page, err := api.Do[api.PaymentPage](client.PayOrder(cmd.Context(), project, id, in))
				if api.HasCode(err, "cluster_full") {
					return fmt.Errorf("%w To do that, add --accept-delay; if there is no room within 7 days, the money goes back by itself", err)
				}
				if err != nil {
					return err
				}
				return c.openPayment(cmd.Context(), page, p, "The payment page is open. Once you have paid, see the order with: berth orders list --project "+project)
			})(cmd, nil)
		},
	}
	c.projectFlag(pay)
	p.flags(pay)
	pay.Flags().BoolVar(&acceptDelay, "accept-delay", false, "accept that the plan starts later while the cluster is full")

	cancel := &cobra.Command{
		Use: "cancel <order ID>", Short: "Cancel an order that is not paid", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := parseID(args[0], "an order")
				if err != nil {
					return err
				}
				o, err := api.Do[api.Order](client.CancelOrder(cmd.Context(), project, id))
				if err != nil {
					return err
				}
				return c.show(o, func(w io.Writer) { say(w, "Cancelled order %s. Nothing was charged.", o.Id) })
			})(cmd, nil)
		},
	}
	c.projectFlag(cancel)

	var file string
	invoice := &cobra.Command{
		Use: "invoice <order ID>", Short: "Download an order's invoice as a PDF", Args: cobra.ExactArgs(1),
		Long: `Download the invoice of a paid order. It is made shortly after the payment. A file that exists is never replaced.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := parseID(args[0], "an order")
				if err != nil {
					return err
				}
				d, err := api.Do[api.InvoiceDownload](client.DownloadInvoice(cmd.Context(), project, id))
				if err != nil {
					return err
				}
				name, err := saveAs(file, d.FileName)
				if err != nil {
					return err
				}
				size, err := c.download(cmd.Context(), d.Url, name)
				if err != nil {
					return err
				}
				return c.show(map[string]any{"file": name, "size_bytes": size}, func(w io.Writer) {
					say(w, "Saved %s.", name)
				})
			})(cmd, nil)
		},
	}
	c.projectFlag(invoice)
	invoice.Flags().StringVar(&file, "file", "", "where to save it (default: the invoice's number, in this folder)")
	return group("orders", "Order, renew and pay for a project's yearly plan", list, create, pay, cancel, invoice)
}

func orderState(o api.Order) string {
	return first(orderStates[o.State], string(o.State))
}

// printOrderNotes says what a customer has to know about an order beside its row in the table.
func printOrderNotes(w io.Writer, o api.Order) {
	if o.State == api.OrderStateCreated && o.PaymentStarted {
		say(w, "\n%s: a payment page was opened, so a payment may be on its way.", o.Id)
	}
	if o.RefundAt != nil {
		say(w, "\n%s: the plan starts when there is room. If there is none on %s, the money goes back by itself.", o.Id, when(*o.RefundAt))
	}
	if o.StopsAt != nil {
		say(w, "\n%s: not renewed. The plan stops covering the project on %s; its apps then run on its credit, or stop.", o.Id, when(*o.StopsAt))
	}
	for _, r := range o.Refunds {
		say(w, "\n%s: %s %s.", o.Id, rupees(r.AmountPaise), first(refundStates[r.State], string(r.State)))
	}
}

func discount(p api.PlanPrice) string {
	if p.DiscountPaise == 0 {
		return "-"
	}
	return fmt.Sprintf("%s (%d%%)", rupees(p.DiscountPaise), p.DiscountPercent)
}

func tax(p api.PlanPrice) string {
	if p.TaxBasisPoints == 0 {
		return "not charged"
	}
	return fmt.Sprintf("%s (%s%%)", rupees(p.TaxPaise), number(float64(p.TaxBasisPoints)/100))
}

func vcpu(millis int) string { return figure(float64(millis)/1000, api.MetricChartUnitVcpu) }

func megabytes(mb int) string { return figure(float64(mb)*(1<<20), api.MetricChartUnitBytes) }
