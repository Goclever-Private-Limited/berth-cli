package cli

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

// commands is every command, with the operation it is there for. TestEveryOperationHasACommand runs each of them
// against an API that checks requests with the contract, so this table cannot claim more than the CLI does.
var commands = []struct {
	args, stdin, op, prints string
}{
	{"login --no-browser", "", "getCliSignIn", "Signed in as sam@example.com"},
	{"search web", "", "searchMine", "web"},
	{"billing", "", "getMyBilling", "stopped: no credit left"},
	{"logout", "", "logout", "Signed out of"},
	{"logout --all", "", "logoutAll", "Signed out everywhere"},
	{"whoami", "", "getMe", "sam@example.com"},
	{"terminals list", "", "listTerminals", "sams-laptop (this one)"},
	{"terminals end " + id1, "", "endTerminal", "Signed that terminal out"},
	{"version --check", "", "getCliSupport", "supports 0.1.0"},
	{"projects list", "", "listProjects", "shop"},
	{"projects create shop --display-name Shop", "", "createProject", "Created project shop in Asia Pacific"},
	{"regions list", "", "listRegions", "no: no room now"},
	{"projects show shop", "", "getProject", "project.view, deploy"},
	{"projects update shop --display-name Shop", "", "updateProject", "shown as Shop"},
	{"projects delete shop --confirm shop", "", "deleteProject", "Deleted project shop"},
	{"projects leave shop", "", "leaveProject", "You left"},
	{"environments list -p shop", "", "listEnvironments", "staging"},
	{"environments show staging -p shop", "", "getEnvironment", "staging"},
	{"apps list -p shop", "", "listApps", "https://web.example.com"},
	{"apps create web -p shop", "", "createApp", "Created app web"},
	{"apps delete web -p shop --confirm web", "", "deleteApp", "Deleted app web"},
	{"deploy ghcr.io/acme/web:v1 -p shop -a web -e staging", "", "startDeploy", "queued"},
	{"deploys list -p shop -a web -e staging", "", "listDeploys", "--before " + id2},
	{"deploys show " + id1 + " -p shop -a web -e staging", "", "getDeploy", "ghcr.io/acme/web:v1"},
	{"deploys cancel " + id1 + " -p shop -a web -e staging", "", "cancelDeploy", "cancelled"},
	{"deploys wait -p shop -a web -e staging", "", "listDeploys", "is live"},
	{"promote -p shop -a web --wait", "", "promoteRelease", "is live"},
	{"rollback " + id2 + " -p shop -a web -e staging", "", "rollbackRelease", "queued"},
	{"status -p shop -a web -e staging", "", "getAppStatus", "1 of 1 copies ready"},
	{"logs -p shop -a web -e staging --filter hello", "", "readLogs", "hello"},
	{"metrics -p shop -e staging", "", "getProjectMetrics", "all apps of shop"},
	{"domains list -p shop -a web -e staging", "", "listOutboundDomains", "These need no approval: *.stripe.com"},
	{"domains add api.example.com --reason Rates -p shop -a web -e staging", "", "addOutboundDomain", "until the request is approved"},
	{"domains remove API.example.com -p shop -a web -e staging", "", "removeOutboundDomain", "Removed API.example.com"},
	{"domains blocked -p shop -a web -e staging", "", "listBlockedDomains", "not approved for this app"},
	{"variables list -p shop -a web -e staging", "", "listVariables", "(secret)"},
	{"variables set LOG_LEVEL debug -p shop -a web -e staging", "", "setVariable", "Set LOG_LEVEL"},
	{"variables remove LOG_LEVEL -p shop -a web -e staging", "", "removeVariable", "Removed LOG_LEVEL"},
	{"variables import - --secret -p shop -a web -e staging", "A=1\nB=2\n", "importVariables", "Imported 2"},
	{"secrets set API_KEY -p shop -a web -e staging", "s3cret\n", "setSecret", "deployed again"},
	{"secrets remove API_KEY -p shop -a web -e staging", "", "removeSecret", "Removed secret API_KEY"},
	{"services list -p shop -e staging", "", "listServices", "off, data kept"},
	{"services on database -p shop -e staging", "", "switchOnService", "Switching on Postgres in staging"},
	{"services off redis -p shop -e staging --confirm redis", "", "switchOffService", "Switching off Redis in staging"},
	{"services wake database -p shop -e staging", "", "wakeDatabase", "Waking Postgres in staging"},
	{"services change-password database -p shop -e staging", "", "changeServicePassword", "Changing the password of Postgres"},
	{"services delete-data database -p shop -e staging --confirm shop", "", "deleteServiceData", "Deleting the data of Postgres"},
	{"copies list -p shop", "", "listDatabaseCopies", "1 MiB"},
	{"copies create -p shop -e staging --wait", "", "createDatabaseCopy", "berth copies download " + id1},
	{"copies download " + id1 + " -p shop", "", "downloadDatabaseCopy", "shop-staging.dump"},
	{"plan", "", "getPlan", "₹7,500 (30%)"},
	{"orders list -p shop", "", "listOrders", "DPL/26-27/00001"},
	{"orders create --years 1 --invoice-to Acme -p shop", "", "createOrder", "1 year: ₹17,500. Nothing is charged yet"},
	{"orders pay " + id1 + " --phone 9876543210 -p shop", "", "payOrder", "berth orders list"},
	{"orders cancel " + id1 + " -p shop", "", "cancelOrder", "Nothing was charged"},
	{"orders invoice " + id1 + " -p shop", "", "downloadInvoice", "Saved DPL-26-27-00001.pdf"},
	{"credit show -p shop", "", "getCredit", "₹450.50"},
	{"credit statement --month 2026-12 -p shop", "", "getCreditStatement", "-₹49.50"},
	{"credit set-limit 1,000 -p shop", "", "setMonthlyLimit", "up to ₹1,000"},
	{"credit add 500 --phone 9876543210 -p shop", "", "createTopUp", "berth credit show"},
	{"scaling show -p shop -a web", "", "getScaling", "₹1 an hour for each copy"},
	{"scaling set --max 3 -p shop -a web", "", "setScaling", "Most copies under load"},
	{"registry show -p shop -a web", "", "getRegistryCredential", "octocat"},
	{"registry set --kind github --username octocat -p shop -a web", "pat", "setRegistryCredential", "octocat"},
	{"registry remove -p shop -a web --confirm web", "", "deleteRegistryCredential", "Removed the registry login"},
	{"registry test ghcr.io/acme/web:v1 -p shop -a web", "", "testRegistryCredential", "can be pulled"},
	{"members list -p shop", "", "listMembers", "sam@example.com"},
	{"members set-role SAM@example.com developer -p shop", "", "updateMember", "is now developer"},
	{"members remove sam@example.com -p shop", "", "removeMember", "Removed sam@example.com"},
	{"invitations list -p shop", "", "listInvitations", "kim@example.com"},
	{"invitations create kim@example.com --role viewer -p shop", "", "createInvitation", "Invited kim@example.com"},
	{"invitations cancel kim@example.com -p shop", "", "cancelInvitation", "Cancelled"},
	{"invitations resend " + id1 + " -p shop", "", "resendInvitation", "new link"},
	{"invitations preview", "https://berth.example.com/invitations/accept#token=abcdefghijklmnopqrstuvwxyzabcdefghijklmnopq", "previewInvitation", "another address"},
	{"invitations accept", "https://berth.example.com/invitations/accept#token=abcdefghijklmnopqrstuvwxyzabcdefghijklmnopq", "acceptInvitation", "You joined shop"},
	{"tokens list -p shop", "", "listTokens", "both"},
	{"tokens create ci -p shop --env staging --expires-in-days 30", "", "createToken", "dpl_shown-once"},
	{"tokens revoke ci -p shop", "", "revokeToken", "Revoked token ci"},
	{"audit list -p shop --action app.create", "", "listProjectAudit", "app.create"},
}

// omission is something the API can do and the CLI cannot, with its reason.
type omission struct {
	name, reason string
	path         *regexp.Regexp
}

// omitted has no operation that a person could want. The contract in this repository already leaves out the operator's
// area, which the CLI may never reach, and the browser's own sign-in.
var omitted = []omission{
	{"webhooks", "only the payment company calls them, with its own signature", regexp.MustCompile(`^/v1/webhooks/`)},
}

func signedIn(t *testing.T, f *fake) {
	t.Helper()
	if err := keyring.Set("berth", f.URL, cliToken); err != nil {
		t.Fatal(err)
	}
}

func TestEveryOperationHasACommand(t *testing.T) {
	called := map[string]bool{}
	for _, format := range []string{"text", "json"} {
		for _, tc := range commands {
			t.Run(format+" "+tc.args, func(t *testing.T) {
				f := newFake(t)
				t.Chdir(t.TempDir()) // for the command that saves a file
				if !strings.HasPrefix(tc.args, "login") {
					signedIn(t, f)
				}
				r := run(t, tc.stdin, append(strings.Fields(tc.args), "-o", format))
				if format == "text" {
					ok(t, r, tc.prints)
				} else if ok(t, r, ""); !json.Valid([]byte(r.out)) {
					t.Fatalf("not JSON:\n%s", r.out)
				}
				if len(f.calls(tc.op)) == 0 {
					t.Fatalf("%q never called %s", tc.args, tc.op)
				}
				for _, q := range f.requests {
					called[q.op] = true
				}
			})
		}
	}

	for path, item := range contract(t).Paths.Map() {
		for method, op := range item.Operations() {
			i := slices.IndexFunc(omitted, func(o omission) bool { return o.path.MatchString(path) })
			switch {
			case called[op.OperationID] && i >= 0:
				t.Errorf("%s has a command now; take %q off the omitted list", op.OperationID, omitted[i].name)
			case !called[op.OperationID] && i < 0:
				t.Errorf("%s %s (%s) has no command. Add one, or add it to omitted with a reason.", method, path, op.OperationID)
			}
		}
	}
	for _, o := range omitted {
		if o.reason == "" {
			t.Errorf("%s is left out without a reason", o.name)
		}
	}
}

// Every command that does something must be in the table, so none ships without being run once.
func TestEveryCommandIsInTheTable(t *testing.T) {
	c := &command{}
	var walk func(prefix string, use []string)
	walk = func(prefix string, use []string) {
		cmd, _, err := c.root().Find(use)
		if err != nil {
			t.Fatal(err)
		}
		for _, sub := range cmd.Commands() {
			if sub.Name() == "help" || sub.Name() == "completion" {
				continue
			}
			name := strings.TrimSpace(prefix + " " + sub.Name())
			if sub.HasSubCommands() {
				walk(name, append(slices.Clone(use), sub.Name()))
				continue
			}
			if !slices.ContainsFunc(commands, func(tc struct{ args, stdin, op, prints string }) bool {
				return tc.args == name || strings.HasPrefix(tc.args, name+" ")
			}) {
				t.Errorf("berth %s is not in the table", name)
			}
		}
	}
	walk("", nil)
}
