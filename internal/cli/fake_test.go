package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/zalando/go-keyring"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

const (
	cliToken     = "dplc_test"
	projectToken = "dpl_test"
	id1          = "11111111-1111-4111-8111-111111111111"
	id2          = "22222222-2222-4222-8222-222222222222"
)

func contract(t *testing.T) *openapi3.T {
	t.Helper()
	doc, err := openapi3.NewLoader().LoadFromFile("../../openapi/berth.v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// answer is what the fake API says to one request.
type answer struct {
	status int
	body   string
}

// request is one call the fake API received.
type request struct {
	op, method, path, body string
	header                 http.Header
}

// fake is an API that holds every request, and every answer it gives, to the contract.
type fake struct {
	*httptest.Server
	t *testing.T

	mu       sync.Mutex
	requests []request
	answers  map[string][]answer // by operation; the last one repeats
}

func newFake(t *testing.T) *fake {
	t.Helper()
	keyring.MockInit()
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": home, "AppData": home,
		envToken: "", envProject: "", envApp: "", envEnvironment: ""} {
		t.Setenv(k, v)
	}
	doc := contract(t)
	doc.Servers = nil
	router, err := gorillamux.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}
	f := &fake{t: t, answers: map[string][]answer{}}
	for op, body := range defaults {
		f.answers[op] = []answer{{0, body}}
	}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/idp/") {
			f.idp(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/files/") { // the file store, which is not the API
			f.mu.Lock()
			f.requests = append(f.requests, request{op: "/files/", method: r.Method, path: r.URL.RequestURI(), header: r.Header.Clone()})
			f.mu.Unlock()
			if r.URL.Path != "/files/shop.dump" {
				w.WriteHeader(http.StatusForbidden)
			}
			_, _ = io.WriteString(w, "PGDMP")
			return
		}
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		route, params, err := router.FindRoute(r)
		if err != nil {
			t.Errorf("%s %s is not in the contract: %v", r.Method, r.URL.Path, err)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		in := &openapi3filter.RequestValidationInput{Request: r, PathParams: params, Route: route,
			Options: &openapi3filter.Options{AuthenticationFunc: authenticate}}
		if err := openapi3filter.ValidateRequest(r.Context(), in); err != nil {
			t.Errorf("%s breaks the contract: %v", route.Operation.OperationID, err)
		}
		op := route.Operation.OperationID
		f.mu.Lock()
		f.requests = append(f.requests, request{op, r.Method, r.URL.RequestURI(), string(raw), r.Header.Clone()})
		queue := f.answers[op]
		a := answer{0, ""}
		if len(queue) > 0 {
			a = queue[0]
		}
		if len(queue) > 1 {
			f.answers[op] = queue[1:]
		}
		f.mu.Unlock()
		if a.status == 0 {
			for _, s := range []int{200, 201, 202, 204} {
				if route.Operation.Responses.Status(s) != nil {
					a.status = s
				}
			}
		}
		a.body = strings.ReplaceAll(a.body, "$URL", f.URL)
		w.Header().Set("Content-Type", "application/json")
		if a.status < 500 && a.status != http.StatusUpgradeRequired {
			if err := openapi3filter.ValidateResponse(r.Context(), (&openapi3filter.ResponseValidationInput{
				RequestValidationInput: in, Status: a.status, Header: w.Header()}).SetBodyBytes([]byte(a.body))); err != nil {
				t.Errorf("the fake answer to %s breaks the contract: %v", op, err)
			}
		}
		w.WriteHeader(a.status)
		_, _ = io.WriteString(w, a.body)
	}))
	t.Cleanup(f.Close)
	t.Setenv(envURL, f.URL)
	return f
}

func authenticate(_ context.Context, in *openapi3filter.AuthenticationInput) error {
	want := map[string]string{"cli": cliToken, "token": projectToken}[in.SecuritySchemeName]
	if in.RequestValidationInput.Request.Header.Get("Authorization") != "Bearer "+want {
		return errors.New("wrong token for " + in.SecuritySchemeName)
	}
	return nil
}

// idp is the sign-in service of a device login: pending once, then approved.
func (f *fake) idp(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	polls := 0
	for _, q := range f.requests {
		if q.op == r.URL.Path {
			polls++
		}
	}
	f.requests = append(f.requests, request{op: r.URL.Path, method: r.Method, body: r.Form.Encode(), header: r.Header.Clone()})
	f.mu.Unlock()
	switch {
	case r.URL.Path == "/idp/device":
		_, _ = io.WriteString(w, `{"device_code":"dev","user_code":"123-456","verification_uri":"`+f.URL+`/idp/go","verification_uri_complete":"`+f.URL+`/idp/go?code=123","expires_in":600,"interval":1}`)
	case polls == 0:
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"error":"authorization_pending"}`)
	default:
		_, _ = io.WriteString(w, `{"access_token":"`+cliToken+`","token_type":"Bearer","expires_in":7776000}`)
	}
}

func (f *fake) on(op string, answers ...answer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[op] = answers
}

func (f *fake) calls(op string) []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []request
	for _, r := range f.requests {
		if r.op == op {
			out = append(out, r)
		}
	}
	return out
}

// result is what one run of the CLI did.
type result struct {
	code     int
	out, err string
	opened   []string
	paid     string // the page that berth served for the payment company's form
}

type option func(*command)

func typing(password string) option {
	return func(c *command) {
		c.interactive = true
		c.readPassword = func() (string, error) { return password, nil }
	}
}

func run(t *testing.T, stdin string, args []string, options ...option) result {
	t.Helper()
	var out, errOut bytes.Buffer
	r := result{}
	c := &command{version: "1.2.3", in: strings.NewReader(stdin), out: &out, err: &errOut, http: api.HTTPClient(),
		openBrowser: func(u string) error {
			r.opened = append(r.opened, u)
			if strings.Contains(u, "/pay/") {
				r.paid = fetch(t, u, "")
			}
			return nil
		},
		readPassword: func() (string, error) { return "", errors.New("nobody is typing") },
		sleep:        func(ctx context.Context, _ time.Duration) error { return context.Cause(ctx) }}
	for _, o := range options {
		o(c)
	}
	r.code = c.run(context.Background(), args)
	r.out, r.err = out.String(), errOut.String()
	return r
}

// fetch reads a page as a browser on this machine does, under another host name when one is given.
func fetch(t *testing.T, address, host string) string {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.Status + "\n" + string(b)
}

func ok(t *testing.T, r result, want string) {
	t.Helper()
	if r.code != 0 || !strings.Contains(r.out, want) {
		t.Fatalf("want success with %q, got exit %d\nstdout: %s\nstderr: %s", want, r.code, r.out, r.err)
	}
}

func fails(t *testing.T, r result, want string) {
	t.Helper()
	if r.code == 0 || !strings.Contains(r.err, want) {
		t.Fatalf("want a failure with %q, got exit %d\nstdout: %s\nstderr: %s", want, r.code, r.out, r.err)
	}
}

func apiError(code, message string) string {
	b, _ := json.Marshal(map[string]any{"error": map[string]string{"code": code, "message": message, "request_id": "r1"}})
	return string(b)
}

func deploy(state, extra string) string {
	return `{"id":"` + id1 + `","app":"web","environment":"staging","image":"ghcr.io/acme/web:v1","digest":"","state":"` + state + `",
"port":3000,"health_path":"/up","cpu_millis":500,"memory_mb":1024,"write_to_disk":true,"requested_by":{"kind":"user","name":"Sam"},
"source":"cli","promoted_from":null,"created_at":"2026-01-02T03:04:05Z","started_at":null,"finished_at":null` + extra + `}`
}

const (
	at       = `"2026-01-02T03:04:05Z"`
	user     = `{"id":"` + id1 + `","email":"sam@example.com","name":"Sam","created_at":` + at + `}`
	project  = `{"name":"shop","display_name":"Shop","created_at":` + at + `,"role":"owner","region":"ap","region_name":"Asia Pacific","apps_domain":"example.com","permissions":["project.view","deploy"],"environments":[{"name":"production"},{"name":"staging"}]}`
	app      = `{"name":"web","created_at":` + at + `,"addresses":{"production":"https://web.example.com","staging":"https://web-staging.example.com"}}`
	member   = `{"user_id":"` + id1 + `","email":"sam@example.com","name":"Sam","role":"developer","is_you":false,"joined_at":` + at + `}`
	invited  = `{"id":"` + id1 + `","email":"kim@example.com","role":"viewer","status":"pending","invited_by_name":"Sam","created_at":` + at + `,"expires_at":` + at + `,"sent_at":null}`
	token    = `{"id":"` + id1 + `","name":"ci","hint":"abcd","role":"developer","environment":null,"created_by_name":"Sam","created_at":` + at + `,"expires_at":` + at + `,"last_used_at":null}`
	saved    = `{"configured":true,"kind":"github","host":"ghcr.io","username":"octocat","updated_at":` + at + `}`
	domain   = `{"id":"` + id1 + `","domain":"api.example.com","state":"pending","preapproved":false,"reason":"Rates","note":"","requested_by":"Sam","requested_at":` + at + `}`
	refused  = `{"id":"` + id2 + `","domain":"api.example.com","state":"refused","preapproved":false,"reason":"","note":"Say\nwhy.","requested_by":"Sam","requested_at":` + at + `,"decided_at":` + at + `}`
	postgres = `{"name":"database","state":"off","enabled":false,"has_kept_data":true,"variables":["DATABASE_URL"],"restarts_apps":1,"database":{"connection_limit":10,"size_limit_bytes":262144000,"size_bytes":220200960,"size_state":"near_limit","needs_plan":false}}`
	cache    = `{"name":"redis","state":"on","enabled":true,"has_kept_data":false,"variables":["REDIS_URL"],"restarts_apps":1,"redis":{"memory_limit_bytes":67108864}}`
	price    = `{"id":"` + id1 + `","years":1,"list_paise":2500000,"discount_percent":30,"discount_paise":750000,"tax_basis_points":0,"tax_paise":0,"total_paise":1750000}`
	limits   = `{"cpu_millis":1000,"memory_mb":4096,"database_mb":1024,"database_connections":10}`
	plan     = `{"name":"Standard","services":["database","redis"],"production":` + limits + `,"staging":` + limits + `,"prices":[` + price + `]}`
	credit   = `{"has_plan":false,"balance_paise":45050,"monthly_limit_paise":100000,"spent_paise":4950,"forecast_paise":120000,"running_units":1,"lasts_until":` + at + `,"rate":{"unit_cpu_millis":250,"unit_memory_mb":1024,"paise_per_hour":100},"payments_open":true,"cluster_full":false,"top_up_min_paise":50000,"top_up_max_paise":10000000}`
	scaling  = `{"min_copies":1,"max_copies":3,"chosen":true,"most_copies":4,"paise_per_hour":100,"database_connections":10}`
	payment  = `{"url":"$URL/idp/checkout","fields":{"payment_session_id":"session \"1\""}}`
	logs     = `{"copy":"web-1","previous":false,"truncated":false,"lines":[{"at":` + at + `,"text":"hello"}]}`
)

const (
	billingInOrder = `{"project":"books","display_name":"Books","has_plan":true,"plan_name":"Standard","plan_ends_at":"2027-12-01T19:00:00Z","balance_paise":0,"spent_paise":0,"forecast_paise":0,"near_limit":false,"low_credit":false}`
	billingStopped = `{"project":"shop","display_name":"Shop","has_plan":false,"balance_paise":0,"spent_paise":4950,"monthly_limit_paise":100000,"forecast_paise":4950,"near_limit":false,"low_credit":true,"stopped":{"reason":"no_credit","since":"2026-12-02T03:04:05Z"}}`
)

func order(state, extra string) string {
	return `{"id":"` + id1 + `","state":"` + state + `","plan_name":"Standard","price":` + price + `,"billing_name":"Acme","ordered_by_name":"Sam","created_at":` + at + `,"payment_started":false,"refunds":[]` + extra + `}`
}

func dbCopy(state, extra string) string {
	return `{"id":"` + id1 + `","environment":"staging","file_name":"shop-staging.dump","state":"` + state + `","created_at":` + at + `,"requested_by_name":"Sam"` + extra + `}`
}

// metrics has a chart in every state, and among the points a zero and one that was not recorded.
const metrics = `{"environment":"staging","range":"24h","step_seconds":300,"peak_seconds":300,"generated_at":` + at + `,
"timestamps":["2026-01-02T03:00:00Z","2026-01-02T03:05:00Z","2026-01-02T03:10:00Z"],"requests_total":0,"requests_total_state":"has_data",
"error_share":null,"error_share_state":"no_data","charts":[
{"id":"request_rate","unit":"per_second","state":"has_data","series":[{"id":"total","values":[0,1.5,null]}]},
{"id":"error_share","unit":"share","state":"no_data","series":[]},
{"id":"response_time","unit":"seconds","state":"query_failed","series":[]},
{"id":"cpu","unit":"vcpu","state":"has_data","limit":2,"series":[{"id":"average","values":[0,0,0]},{"id":"peak","values":[null,null,null]}]},
{"id":"database_size","unit":"bytes","state":"not_available","series":[]}]}`

// defaults is the answer to each operation that has one.
var defaults = map[string]string{
	"getCliSignIn":           `{"client_id":"the-cli","device_authorization_url":"$URL/idp/device","token_url":"$URL/idp/token","scopes":[]}`,
	"getCliSupport":          `{"minimum_version":"0.1.0"}`,
	"getMe":                  user,
	"createFirstProject":     `{"choose_region":false}`,
	"searchMine":             `{"projects":[{"name":"shop","display_name":"Shop"}],"apps":[{"project":"shop","project_display_name":"Shop","name":"web"}]}`,
	"getMyBilling":           `{"projects":[` + billingInOrder + `,` + billingStopped + `]}`,
	"listTerminals":          `{"items":[{"id":"` + id1 + `","device_name":"sams-laptop","client":"berth 1.2.3","created_at":` + at + `,"last_seen_at":` + at + `,"expires_at":` + at + `,"current":true}]}`,
	"wakeDatabase":           postgres,
	"listProjects":           `{"items":[{"name":"shop","display_name":"Shop","role":"owner","created_at":` + at + `}]}`,
	"createProject":          project,
	"listRegions":            `{"items":[{"id":"ap","name":"Asia Pacific","open":true,"apps_domain":"example.com"},{"id":"eu","name":"Europe","open":false,"closed_because":"full"}]}`,
	"getProject":             project,
	"updateProject":          project,
	"listEnvironments":       `{"items":[{"name":"production"},{"name":"staging"}]}`,
	"getEnvironment":         `{"name":"staging"}`,
	"listApps":               `{"items":[` + app + `]}`,
	"createApp":              app,
	"listDeploys":            `{"items":[` + deploy("live", "") + `],"next_before":"` + id2 + `"}`,
	"startDeploy":            deploy("queued", ""),
	"getDeploy":              deploy("live", ""),
	"cancelDeploy":           deploy("cancelled", ""),
	"promoteRelease":         deploy("queued", ""),
	"rollbackRelease":        deploy("queued", ""),
	"getAppStatus":           `{"environment":"staging","deployed":true,"desired":1,"updated":1,"ready":1,"available":1,"without_room":0,"copies":[{"name":"web-1","phase":"running","ready":true,"restarts":2,"started_at":` + at + `}]}`,
	"readLogs":               logs,
	"listOutboundDomains":    `{"items":[` + refused + `,` + domain + `],"preapproved":["*.stripe.com"]}`,
	"addOutboundDomain":      domain,
	"listBlockedDomains":     `{"proxy":true,"items":[{"host":"api.example.com","reason":"not_approved","count":3,"last_at":` + at + `,"requestable":true}]}`,
	"getProjectMetrics":      metrics,
	"listVariables":          `{"items":[{"name":"LOG_LEVEL","secret":false,"value":"debug","updated_at":` + at + `},{"name":"API_KEY","secret":true,"value":null,"updated_at":` + at + `}]}`,
	"setVariable":            `{"variable":{"name":"LOG_LEVEL","secret":false,"value":"debug","updated_at":` + at + `},"deploy":null}`,
	"setSecret":              `{"variable":{"name":"API_KEY","secret":true,"value":null,"updated_at":` + at + `},"deploy":` + deploy("queued", "") + `}`,
	"importVariables":        `{"imported":2,"deploy":null}`,
	"listServices":           `{"items":[` + postgres + `,` + cache + `]}`,
	"switchOnService":        postgres,
	"switchOffService":       cache,
	"changeServicePassword":  postgres,
	"deleteServiceData":      postgres,
	"getPlan":                plan,
	"listOrders":             `{"items":[` + order("active", `,"invoice":{"number":"DPL/26-27/00001","available":true,"issued_at":`+at+`}`) + `],"payments_open":true,"cluster_full":false}`,
	"createOrder":            order("created", ""),
	"payOrder":               payment,
	"cancelOrder":            order("cancelled", ""),
	"getCredit":              credit,
	"setMonthlyLimit":        credit,
	"createTopUp":            payment,
	"getCreditStatement":     `{"month":"2026-12","opening_paise":0,"closing_paise":45050,"entries":[{"kind":"usage","amount_paise":-4950,"at":"2026-12-01T18:30:00Z"},{"kind":"top_up","amount_paise":50000,"at":"2026-12-01T10:00:00Z"}],"usage":[{"day":"2026-12-02","app":"web","environment":"production","unit_minutes":2970}]}`,
	"getScaling":             scaling,
	"setScaling":             scaling,
	"listDatabaseCopies":     `{"available":true,"databases":["staging"],"items":[` + dbCopy("ready", `,"size_bytes":1048576,"expires_at":`+at) + `]}`,
	"createDatabaseCopy":     dbCopy("queued", ""),
	"downloadDatabaseCopy":   `{"url":"$URL/files/shop.dump?signature=s3cret","file_name":"shop-staging.dump","expires_at":` + at + `}`,
	"downloadInvoice":        `{"url":"$URL/files/shop.dump?signature=s3cret","file_name":"DPL-26-27-00001.pdf","expires_at":` + at + `}`,
	"getRegistryCredential":  saved,
	"setRegistryCredential":  saved,
	"testRegistryCredential": `{"ok":true,"message":"The image can be pulled."}`,
	"listMembers":            `{"items":[` + member + `]}`,
	"updateMember":           member,
	"listInvitations":        `{"items":[` + invited + `]}`,
	"createInvitation":       invited,
	"resendInvitation":       invited,
	"previewInvitation":      `{"project_name":"shop","project_display_name":"Shop","role":"viewer","email":"kim@example.com","email_matches":false,"invited_by_name":"Sam","expires_at":` + at + `}`,
	"acceptInvitation":       project,
	"listTokens":             `{"items":[` + token + `]}`,
	"createToken":            `{"token":` + token + `,"secret":"dpl_shown-once"}`,
	"listProjectAudit":       `{"items":[{"id":7,"occurred_at":` + at + `,"actor_type":"user","actor_label":"sam@example.com","source":"cli","action":"app.create","target_type":"app","target_label":"web","details":{"a":1},"project_name":"shop"}],"next_before":7}`,
}
