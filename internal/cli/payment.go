package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/Goclever-Private-Limited/berth-cli/internal/api"
)

// paymentWait is how long the local page waits for the browser.
const paymentWait = 10 * time.Minute

var paymentForm = template.Must(template.New("payment").Parse(`<!doctype html>
<html lang="en">
<meta charset="utf-8">
<title>Go to payment</title>
<form method="post" action="{{.Page.Url}}">
{{range $name, $value := .Page.Fields}}<input type="hidden" name="{{$name}}" value="{{$value}}">
{{end}}<p>You pay on the page of {{.Host}}.</p>
<button>Go to payment</button>
</form>
<script nonce="{{.Nonce}}">document.forms[0].submit()</script>
</html>
`))

// paying is the flags of commands that open a payment page.
type paying struct {
	phone     string
	noBrowser bool
}

func (p *paying) flags(cmd *cobra.Command) {
	cmd.Flags().StringVar(&p.phone, "phone", "", "your Indian mobile number, which the payment company asks for (default: berth asks)")
	cmd.Flags().BoolVar(&p.noBrowser, "no-browser", false, "only print the address of the payment page")
}

// number returns the mobile number. Deployer passes it on to the payment company and does not keep it.
func (p *paying) number(c *command) (string, error) {
	if p.phone == "" && c.interactive {
		_, _ = fmt.Fprint(c.err, "Mobile number, for the payment company: ")
		line, err := bufio.NewReader(c.in).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		p.phone = strings.TrimSpace(line)
	}
	if p.phone == "" {
		return "", errors.New("give your mobile number with --phone; the payment company asks for it")
	}
	return p.phone, nil
}

// openPayment sends the person's browser to the payment company. The page there opens only by posting a form, which a
// link cannot do, so berth serves that form to this machine's browser until it was fetched. Scripts get the form itself.
func (c *command) openPayment(ctx context.Context, page api.PaymentPage, p paying, after string) error {
	if c.output == "json" {
		return c.show(page, nil)
	}
	target, err := url.Parse(page.Url)
	if err != nil || !api.SafeAddress(page.Url) {
		return fmt.Errorf("the API named an unsafe payment address, %q", page.Url)
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("open a page for the browser on this machine: %w", err)
	}
	path, nonce := "/pay/"+rand.Text(), rand.Text()
	host := listener.Addr().String()
	fetched := make(chan struct{})
	var once sync.Once
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The Host check keeps a website that points its own name at this machine from reading the form.
		if r.Method != http.MethodGet || r.URL.Path != path || r.Host != host {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; script-src 'nonce-"+nonce+"'")
		if paymentForm.Execute(w, map[string]any{"Page": page, "Host": target.Hostname(), "Nonce": nonce}) == nil {
			once.Do(func() { close(fetched) })
		}
	})}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	defer func() { _ = server.Close() }()

	link := "http://" + host + path
	c.note("You pay on the page of %s. Open it in a browser on this machine:\n%s", target.Hostname(), link)
	if !p.noBrowser {
		if err := c.openBrowser(link); err != nil {
			c.note("The browser did not open: %v", err)
		}
	}
	ctx, cancel := context.WithTimeoutCause(ctx, paymentWait, errors.New("nobody opened the payment page, so nothing was paid; run the command again"))
	defer cancel()
	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case err := <-failed:
		return fmt.Errorf("serve the payment page: %w", err)
	case <-fetched:
	}
	// Shutdown lets the answer reach the browser before berth ends.
	ending, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	_ = server.Shutdown(ending)
	say(c.out, "%s", after)
	return nil
}
