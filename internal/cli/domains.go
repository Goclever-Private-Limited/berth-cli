package cli

import (
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

var blockedReasons = map[api.BlockedDomainReason]string{
	api.NotApproved:    "not approved for this app",
	api.PrivateAddress: "leads to a private address",
	api.PortNot443:     "only port 443 is allowed",
	api.NotHttps:       "only HTTPS is allowed",
	api.Other:          "refused",
}

func (c *command) domainsCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List the outside domains an app may reach, and open requests", Args: cobra.NoArgs,
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, _ []string) error {
			l, err := api.Do[api.OutboundDomainList](client.ListOutboundDomains(cmd.Context(), t.project, t.app, t.env))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, d := range l.Items {
					rows = append(rows, []string{d.Domain, string(d.State), first(text(d.AllowedDomain), "-"), d.RequestedBy, when(d.RequestedAt), oneLine(d.Note)})
				}
				table(w, "The app may not reach any outside domain.", []string{"DOMAIN", "STATE", "ALLOWS", "BY", "ASKED", "ANSWER"}, rows)
				if len(l.Preapproved) > 0 {
					say(w, "\nThese need no approval: %s", strings.Join(l.Preapproved, ", "))
				}
			})
		}),
	}
	c.environmentFlags(list)

	var reason string
	add := &cobra.Command{
		Use: "add <domain>", Short: "Let an app reach an outside domain, or ask for it", Args: cobra.ExactArgs(1),
		Long: `Let an app reach an outside domain over HTTPS. Give one exact name, such as api.stripe.com. A pre-approved domain
works within a minute. Any other needs --reason and waits for approval; you get the decision by email.

Each environment has its own list.`,
		Example: `  berth domains add api.stripe.com --reason "Card payments" --project shop --app web --env production`,
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			in := api.OutboundDomainInput{Domain: args[0]}
			if reason != "" {
				in.Reason = &reason
			}
			d, err := api.Do[api.OutboundDomain](client.AddOutboundDomain(cmd.Context(), t.project, t.app, t.env, in))
			if err != nil {
				return err
			}
			return c.show(d, func(w io.Writer) {
				switch d.State {
				case api.DomainStateApproved:
					say(w, "%s may reach %s from %s, within a minute.", t.app, first(text(d.AllowedDomain), d.Domain), t.env)
				case api.DomainStatePending:
					say(w, "Asked for %s. %s cannot reach it until the request is approved; you get the decision by email.", d.Domain, t.app)
				default:
					say(w, "%s is %s.", d.Domain, d.State)
				}
			})
		}),
	}
	c.environmentFlags(add)
	add.Flags().StringVar(&reason, "reason", "", "why the app needs it; required unless the domain is pre-approved")

	remove := &cobra.Command{
		Use: "remove <domain or ID>", Short: "Remove a domain, or withdraw a request", Args: cobra.ExactArgs(1),
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, args []string) error {
			l, err := api.Do[api.OutboundDomainList](client.ListOutboundDomains(cmd.Context(), t.project, t.app, t.env))
			if err != nil {
				return err
			}
			// Refused and removed ones stay in the list, but only these two can be taken away.
			open := slices.DeleteFunc(slices.Clone(l.Items), func(d api.OutboundDomain) bool {
				return d.State != api.DomainStateApproved && d.State != api.DomainStatePending
			})
			id, err := find(args[0], "approved or requested domain", open,
				func(d api.OutboundDomain) (uuid.UUID, string) { return d.Id, d.Domain })
			if err != nil {
				return err
			}
			if err := api.Done(client.RemoveOutboundDomain(cmd.Context(), t.project, t.app, t.env, id)); err != nil {
				return err
			}
			return c.done("Removed %s from %s in %s.", args[0], t.app, t.env)
		}),
	}
	c.environmentFlags(remove)

	blocked := &cobra.Command{
		Use: "blocked", Short: "List what an app tried to reach and could not", Args: cobra.NoArgs,
		Long: `List the outside domains an app was recently refused, newest first. The record starts again when the app's list
of domains changes. An app without any approved domain has no way out at all, and then nothing is recorded.`,
		RunE: c.onTarget(func(cmd *cobra.Command, client *api.Client, t target, _ []string) error {
			l, err := api.Do[api.BlockedDomainList](client.ListBlockedDomains(cmd.Context(), t.project, t.app, t.env))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				if !l.Proxy {
					say(w, "%s has no approved domain in %s, so it cannot reach the internet and nothing is recorded.", t.app, t.env)
					return
				}
				rows, ask := [][]string{}, false
				for _, b := range l.Items {
					rows = append(rows, []string{b.Host, first(blockedReasons[b.Reason], string(b.Reason)), strconv.Itoa(b.Count), when(b.LastAt)})
					ask = ask || b.Requestable
				}
				table(w, "Nothing was refused recently.", []string{"HOST", "WHY", "TIMES", "LAST"}, rows)
				if ask {
					say(w, "\nAsk for one that is not approved with: berth domains add <domain> --reason <why>")
				}
			})
		}),
	}
	c.environmentFlags(blocked)
	return group("domains", "Manage the outside domains an app may reach", list, add, remove, blocked)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// environmentTarget is a project's environment, without an app.
func (c *command) environmentTarget() (string, api.EnvironmentName, error) {
	project, err := c.projectName()
	if err != nil {
		return "", "", err
	}
	raw, err := need(c.environment, envEnvironment, "env")
	if err != nil {
		return "", "", err
	}
	env, err := environment(raw)
	return project, env, err
}
