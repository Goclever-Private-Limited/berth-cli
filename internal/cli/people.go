package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

// find picks the one item whose ID or name was given, so nobody has to copy an ID.
func find[T any](given, what string, items []T, key func(T) (uuid.UUID, string)) (uuid.UUID, error) {
	found := []uuid.UUID{}
	for _, item := range items {
		id, name := key(item)
		if id.String() == strings.ToLower(given) {
			return id, nil
		}
		if strings.EqualFold(name, given) {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 0:
		return uuid.Nil, fmt.Errorf("the project has no %s %q", what, given)
	case 1:
		return found[0], nil
	}
	return uuid.Nil, fmt.Errorf("the project has more than one %s %q; use its ID", what, given)
}

func parseRole(raw string) (api.Role, error) {
	r := api.Role(raw)
	if !r.Valid() {
		return "", errors.New("the role must be owner, admin, developer or viewer")
	}
	return r, nil
}

func (c *command) membersCmd() *cobra.Command {
	member := func(ctx context.Context, client *api.Client, project, given string) (uuid.UUID, error) {
		l, err := api.Do[api.MemberList](client.ListMembers(ctx, project))
		if err != nil {
			return uuid.Nil, err
		}
		return find(given, "member", l.Items, func(m api.Member) (uuid.UUID, string) { return m.UserId, m.Email })
	}
	list := &cobra.Command{
		Use: "list", Short: "List a project's members", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			l, err := api.Do[api.MemberList](client.ListMembers(cmd.Context(), project))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, m := range l.Items {
					rows = append(rows, []string{m.Email, m.Name, string(m.Role), when(m.JoinedAt)})
				}
				table(w, "The project has no members.", []string{"EMAIL", "NAME", "ROLE", "JOINED"}, rows)
			})
		}),
	}
	c.projectFlag(list)

	setRole := &cobra.Command{
		Use: "set-role <email or ID> <role>", Short: "Change a member's role", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			role, err := parseRole(args[1])
			if err != nil {
				return err
			}
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := member(cmd.Context(), client, project, args[0])
				if err != nil {
					return err
				}
				m, err := api.Do[api.Member](client.UpdateMember(cmd.Context(), project, id, api.UpdateMember{Role: role}))
				if err != nil {
					return err
				}
				return c.show(m, func(w io.Writer) { say(w, "%s is now %s.", m.Email, m.Role) })
			})(cmd, nil)
		},
	}
	c.projectFlag(setRole)

	remove := &cobra.Command{
		Use: "remove <email or ID>", Short: "Remove a member", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := member(cmd.Context(), client, project, args[0])
				if err != nil {
					return err
				}
				if err := api.Done(client.RemoveMember(cmd.Context(), project, id)); err != nil {
					return err
				}
				return c.done("Removed %s from %s.", args[0], project)
			})(cmd, nil)
		},
	}
	c.projectFlag(remove)
	return group("members", "Manage who is in a project", list, setRole, remove)
}

func (c *command) invitationsCmd() *cobra.Command {
	invitation := func(ctx context.Context, client *api.Client, project, given string) (uuid.UUID, error) {
		l, err := api.Do[api.InvitationList](client.ListInvitations(ctx, project))
		if err != nil {
			return uuid.Nil, err
		}
		return find(given, "invitation for", l.Items, func(i api.Invitation) (uuid.UUID, string) { return i.Id, i.Email })
	}
	list := &cobra.Command{
		Use: "list", Short: "List open invitations", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			l, err := api.Do[api.InvitationList](client.ListInvitations(cmd.Context(), project))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, i := range l.Items {
					rows = append(rows, []string{i.Email, string(i.Role), string(i.Status), i.InvitedByName, when(i.ExpiresAt)})
				}
				table(w, "There are no open invitations.", []string{"EMAIL", "ROLE", "STATUS", "INVITED BY", "EXPIRES"}, rows)
			})
		}),
	}
	c.projectFlag(list)

	var role string
	create := &cobra.Command{
		Use: "create <email>", Short: "Invite someone to a project", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			as, err := parseRole(role)
			if err != nil {
				return err
			}
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				i, err := api.Do[api.Invitation](client.CreateInvitation(cmd.Context(), project,
					api.CreateInvitation{Email: openapi_types.Email(args[0]), Role: as}))
				if err != nil {
					return err
				}
				return c.show(i, func(w io.Writer) { say(w, "Invited %s as %s until %s.", i.Email, i.Role, when(i.ExpiresAt)) })
			})(cmd, nil)
		},
	}
	c.projectFlag(create)
	create.Flags().StringVar(&role, "role", "", "owner, admin, developer or viewer")
	_ = create.MarkFlagRequired("role")

	cancel := &cobra.Command{
		Use: "cancel <email or ID>", Short: "Cancel an invitation", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := invitation(cmd.Context(), client, project, args[0])
				if err != nil {
					return err
				}
				if err := api.Done(client.CancelInvitation(cmd.Context(), project, id)); err != nil {
					return err
				}
				return c.done("Cancelled the invitation for %s.", args[0])
			})(cmd, nil)
		},
	}
	c.projectFlag(cancel)

	resend := &cobra.Command{
		Use: "resend <email or ID>", Short: "Send an invitation again with a new link", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				id, err := invitation(cmd.Context(), client, project, args[0])
				if err != nil {
					return err
				}
				i, err := api.Do[api.Invitation](client.ResendInvitation(cmd.Context(), project, id))
				if err != nil {
					return err
				}
				return c.show(i, func(w io.Writer) { say(w, "Sent %s a new link. Earlier links no longer work.", i.Email) })
			})(cmd, nil)
		},
	}
	c.projectFlag(resend)

	// The link signs nobody in, but it lets its finder see who was invited, so it is read like a secret.
	link := func() (*api.Client, api.InvitationToken, error) {
		client, err := c.client()
		if err != nil {
			return nil, api.InvitationToken{}, err
		}
		raw, err := c.secretFrom("", "The invitation link")
		if err != nil {
			return nil, api.InvitationToken{}, err
		}
		return client, api.InvitationToken{Token: invitationToken(raw)}, nil
	}
	preview := &cobra.Command{
		Use: "preview", Short: "See what an invitation link is for", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, token, err := link()
			if err != nil {
				return err
			}
			p, err := api.Do[api.InvitationPreview](client.PreviewInvitation(cmd.Context(), token))
			if err != nil {
				return err
			}
			return c.show(p, func(w io.Writer) {
				fields(w, "Project", p.ProjectDisplayName+" ("+p.ProjectName+")", "Role", string(p.Role), "Invited by", p.InvitedByName,
					"Sent to", p.Email, "Expires", when(p.ExpiresAt))
				if !p.EmailMatches {
					say(w, "This invitation is for another address than the one you are signed in with.")
				}
			})
		},
	}
	accept := &cobra.Command{
		Use: "accept", Short: "Accept an invitation; paste its link, or pipe it in", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, token, err := link()
			if err != nil {
				return err
			}
			p, err := api.Do[api.Project](client.AcceptInvitation(cmd.Context(), token))
			if err != nil {
				return err
			}
			return c.show(p, func(w io.Writer) { say(w, "You joined %s as %s.", p.Name, text(p.Role)) })
		},
	}
	return group("invitations", "Invite people, and accept invitations", list, create, cancel, resend, preview, accept)
}

// invitationToken takes the token out of an emailed link; a bare token is kept as it is.
func invitationToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if _, fragment, ok := strings.Cut(raw, "#"); ok {
		if q, err := url.ParseQuery(fragment); err == nil && q.Get("token") != "" {
			return q.Get("token")
		}
	}
	return raw
}

func (c *command) tokensCmd() *cobra.Command {
	list := &cobra.Command{
		Use: "list", Short: "List a project's tokens", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			l, err := api.Do[api.ProjectTokenList](client.ListTokens(cmd.Context(), project))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, t := range l.Items {
					rows = append(rows, []string{t.Name, t.Hint, string(t.Role), first(text(t.Environment), "both"), whenever(t.LastUsedAt), when(t.ExpiresAt)})
				}
				table(w, "The project has no tokens.", []string{"NAME", "HINT", "ROLE", "ENVIRONMENT", "LAST USED", "EXPIRES"}, rows)
			})
		}),
	}
	c.projectFlag(list)

	var role, env string
	var days int
	create := &cobra.Command{
		Use: "create <name>", Short: "Create a token for a pipeline", Args: cobra.ExactArgs(1),
		Long: `Create a token for a pipeline. The token is printed once, alone on stdout, and cannot be shown again. Store it as
DEPLOYER_TOKEN in your pipeline's secret settings.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			in := api.CreateProjectToken{Name: args[0], Role: api.TokenRole(role)}
			if !in.Role.Valid() {
				return errors.New("--role must be developer or viewer")
			}
			if env != "" { // never from DEPLOYER_ENVIRONMENT: the restriction must be a choice
				e, err := environment(env)
				if err != nil {
					return err
				}
				in.Environment = &e
			}
			if cmd.Flags().Changed("expires-in-days") {
				in.ExpiresInDays = &days
			}
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				t, err := api.Do[api.CreatedProjectToken](client.CreateToken(cmd.Context(), project, in))
				if err != nil {
					return err
				}
				return c.show(t, func(w io.Writer) {
					c.note("Created token %s, valid until %s. It is shown only now:", t.Token.Name, when(t.Token.ExpiresAt))
					say(w, "%s", t.Secret)
				})
			})(cmd, nil)
		},
	}
	c.projectFlag(create)
	create.Flags().StringVar(&role, "role", "developer", "developer or viewer")
	create.Flags().StringVarP(&env, "env", "e", "", "limit the token to staging or production")
	create.Flags().IntVar(&days, "expires-in-days", 0, "how long the token works (default: the API's)")

	revoke := &cobra.Command{
		Use: "revoke <name or ID>", Short: "Revoke a token at once", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
				l, err := api.Do[api.ProjectTokenList](client.ListTokens(cmd.Context(), project))
				if err != nil {
					return err
				}
				id, err := find(args[0], "token", l.Items, func(t api.ProjectToken) (uuid.UUID, string) { return t.Id, t.Name })
				if err != nil {
					return err
				}
				if err := api.Done(client.RevokeToken(cmd.Context(), project, id)); err != nil {
					return err
				}
				return c.done("Revoked token %s.", args[0])
			})(cmd, nil)
		},
	}
	c.projectFlag(revoke)
	return group("tokens", "Manage project tokens for pipelines", list, create, revoke)
}

func (c *command) auditCmd() *cobra.Command {
	var action string
	var before int64
	var limit int
	list := &cobra.Command{
		Use: "list", Short: "List what happened in a project, newest first", Args: cobra.NoArgs,
		RunE: c.onProject(func(cmd *cobra.Command, client *api.Client, project string) error {
			params := &api.ListProjectAuditParams{Limit: &limit}
			if action != "" {
				params.Action = &action
			}
			if before > 0 {
				params.Before = &before
			}
			l, err := api.Do[api.AuditPage](client.ListProjectAudit(cmd.Context(), project, params))
			if err != nil {
				return err
			}
			return c.show(l, func(w io.Writer) {
				rows := [][]string{}
				for _, e := range l.Items {
					details := ""
					if len(e.Details) > 0 {
						b, _ := json.Marshal(e.Details)
						details = string(b)
					}
					rows = append(rows, []string{when(e.OccurredAt), e.ActorLabel, string(e.Source), e.Action, e.TargetLabel, details})
				}
				table(w, "Nothing to show.", []string{"WHEN", "WHO", "FROM", "ACTION", "TARGET", "DETAILS"}, rows)
				if l.NextBefore != nil {
					say(w, "For older entries, add --before %s", strconv.FormatInt(*l.NextBefore, 10))
				}
			})
		}),
	}
	c.projectFlag(list)
	list.Flags().StringVar(&action, "action", "", "only this action, such as deploy.start")
	list.Flags().Int64Var(&before, "before", 0, "only entries older than this number")
	list.Flags().IntVar(&limit, "limit", 50, "how many to list, up to 200")
	return group("audit", "See a project's history", list)
}
