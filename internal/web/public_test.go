package restweb

import (
	"bufio"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const publicAdminMessage = "Factory will not start publicly without an admin account. Set FACTORY_ADMIN_USERNAME and FACTORY_ADMIN_PASSWORD_FILE."

func TestValidatePublicMode(t *testing.T) {
	for _, tc := range []struct {
		name, public, hostname, username, passwordFile string
		want                                           string
	}{
		{"local mode needs nothing", "", "", "", "", ""},
		{"zero is local mode", "0", "localhost", "", "", ""},
		{"public with name and admin", "1", "factory.example.com", "owner", "/var/lib/factory/setup/admin-password", ""},
		{"public without admin", "1", "factory.example.com", "", "", publicAdminMessage},
		{"public without password file", "1", "factory.example.com", "owner", "", publicAdminMessage},
		{"public without username", "1", "factory.example.com", "", "/var/lib/factory/setup/admin-password", publicAdminMessage},
		{"public without a name", "1", "", "owner", "/var/lib/factory/setup/admin-password", "Factory will not start publicly without a domain name. Set FACTORY_UI_HOSTNAME to your domain, such as factory.example.com."},
		{"public at localhost", "1", "localhost", "owner", "/var/lib/factory/setup/admin-password", "Factory will not start publicly without a domain name. Set FACTORY_UI_HOSTNAME to your domain, such as factory.example.com."},
		{"public with an IP address", "1", "203.0.113.7", "owner", "/var/lib/factory/setup/admin-password", "Factory will not start publicly: FACTORY_UI_HOSTNAME \"203.0.113.7\" must be a name, not an IP address: the last part is all digits"},
		{"unknown value", "yes", "factory.example.com", "owner", "/var/lib/factory/setup/admin-password", "FACTORY_PUBLIC must be 1 to put Factory on the internet, or empty"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FACTORY_PUBLIC", tc.public)
			t.Setenv("FACTORY_UI_HOSTNAME", tc.hostname)
			t.Setenv("FACTORY_ADMIN_USERNAME", tc.username)
			t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", tc.passwordFile)
			t.Setenv("FACTORY_ADMIN_PASSWORD", "")
			err := ValidatePublicMode()
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Fatalf("ValidatePublicMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidatePublicModeRefusesPlainAdminPassword(t *testing.T) {
	t.Setenv("FACTORY_PUBLIC", "1")
	t.Setenv("FACTORY_UI_HOSTNAME", "factory.example.com")
	t.Setenv("FACTORY_ADMIN_USERNAME", "owner")
	for _, passwordFile := range []string{"", "/var/lib/factory/setup/admin-password"} {
		t.Setenv("FACTORY_ADMIN_PASSWORD_FILE", passwordFile)
		t.Setenv("FACTORY_ADMIN_PASSWORD", "correct-horse-battery-staple")
		err := ValidatePublicMode()
		if err == nil || !strings.Contains(err.Error(), "a password file is required when the server is public") || strings.Contains(err.Error(), "correct-horse-battery-staple") {
			t.Fatalf("ValidatePublicMode() with FACTORY_ADMIN_PASSWORD and file %q = %v", passwordFile, err)
		}
	}
}

func TestPublicModeNeverTurnsSignInOff(t *testing.T) {
	for _, bind := range []string{"0.0.0.0", "127.0.0.1"} {
		t.Run(bind, func(t *testing.T) {
			t.Setenv("FACTORY_PUBLIC", "1")
			front := sharedNameFront(t, bind, "off", "factory.example.com")
			if front.SignInOff {
				t.Fatal("FACTORY_SIGN_IN=off must not apply to a public Factory")
			}
			if front.SignInNote == "" {
				t.Fatal("expected a log note explaining why sign-in stays required")
			}
		})
	}
}

// The public Caddyfile must serve the same routes and headers as the local one,
// plus HSTS, and must not use Caddy's local CA or turn off the http redirect.
func TestPublicCaddyfileMatchesLocalAndAddsHSTS(t *testing.T) {
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	local, public := read("web-service.Caddyfile"), read("web-service.public.Caddyfile")
	const hsts = "\t\tStrict-Transport-Security \"max-age=31536000\"\n"
	if strings.Contains(local, "Strict-Transport-Security") {
		t.Fatal("local mode must not send HSTS")
	}
	if strings.Count(public, hsts) != 1 {
		t.Fatalf("public Caddyfile must set HSTS once as %q", hsts)
	}
	for _, refused := range []string{"tls internal", "disable_redirects", "localhost"} {
		if strings.Contains(public, refused) {
			t.Errorf("public Caddyfile must not contain %q", refused)
		}
	}
	if !strings.Contains(public, "\n{$FACTORY_UI_HOSTNAME} {\n") {
		t.Error("public Caddyfile must serve FACTORY_UI_HOSTNAME with automatic HTTPS")
	}
	body := func(file string) string {
		start := strings.Index(file, "\theader {\n")
		if start < 0 {
			t.Fatal("site block has no header block")
		}
		return file[start:]
	}
	if got, want := strings.Replace(body(public), hsts, "", 1), body(local); got != want {
		t.Fatalf("public Caddyfile routes drifted from web-service.Caddyfile:\n%s\nwant:\n%s", got, want)
	}
}

// Only the preview of a changed page may be shown in a frame, so only its address goes without the strict headers.
func TestCaddyfilesRefuseFramesExceptThePagePreview(t *testing.T) {
	for _, name := range []string{"web-service.Caddyfile", "web-service.public.Caddyfile", "web-service.ingress.Caddyfile", "web-service.dev.Caddyfile"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		_, strict, found := strings.Cut(string(data), "\t@notPagePreview not path /ui/api/v1/jobs/*/files\n\theader @notPagePreview {\n")
		strict, _, closed := strings.Cut(strict, "\n\t}\n")
		if !found || !closed || !strings.Contains(strict, "X-Frame-Options DENY") {
			t.Errorf("%s must refuse frames everywhere but the page preview", name)
		}
		if name != "web-service.dev.Caddyfile" && !strings.Contains(strict, "frame-ancestors 'none'") {
			t.Errorf("%s must send the dashboard's policy everywhere but the page preview", name)
		}
	}
}

// The Caddyfile behind an Ingress serves the public routes and headers over plain
// HTTP, and the Worker routes. It takes the visitor's address only from the configured Ingress and hands
// the Controller that one address, which the sign-in limits count by.
func TestIngressCaddyfileMatchesPublicAndTrustsOnlyTheIngress(t *testing.T) {
	read := func(name string) (options, body string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		options, body, found := strings.Cut(string(data), "\theader {\n")
		if !found {
			t.Fatalf("%s has no header block", name)
		}
		return options, body
	}
	_, public := read("web-service.public.Caddyfile")
	options, ingress := read("web-service.ingress.Caddyfile")
	const proxy = "reverse_proxy controller:8080"
	const oneAddress = proxy + " {\n\t\t\t\t# One address, the visitor's. The Controller counts failed sign-ins by it.\n\t\t\t\theader_up X-Forwarded-For {client_ip}\n\t\t\t}"
	if strings.Count(ingress, oneAddress) != 1 {
		t.Fatalf("ingress Caddyfile must replace X-Forwarded-For once as %q", oneAddress)
	}
	before, rest, opened := strings.Cut(ingress, "\t\t# Workers on other machines, ")
	_, after, closed := strings.Cut(rest, "\t\trespond @refusedWorker 403\n")
	if !opened || !closed {
		t.Fatal("ingress Caddyfile has no block for Workers on other machines")
	}
	if got := strings.Replace(before+after, oneAddress, proxy, 1); got != public {
		t.Fatalf("ingress Caddyfile routes drifted from web-service.public.Caddyfile:\n%s\nwant:\n%s", got, public)
	}
	for _, line := range []string{
		"\tadmin off\n",
		"\tauto_https off\n",
		"\t\ttrusted_proxies static {$FACTORY_INGRESS_ADDRESSES:127.0.0.1/32}\n",
		"\t\ttrusted_proxies_strict\n",
		"\nhttp://{$FACTORY_UI_HOSTNAME}:{$FACTORY_HTTP_PORT:8080} {\n",
	} {
		if !strings.Contains(options, line) {
			t.Errorf("ingress Caddyfile lacks %q", line)
		}
	}
	if strings.Contains(options, "private_ranges") {
		t.Error("ingress Caddyfile must not trust every private address: visitors on a home network have one")
	}
}

// Runs the real Caddyfile. A Worker on another machine reaches the Worker routes
// and nothing else, and only from the addresses in FACTORY_WORKER_ADDRESSES.
func TestIngressCaddyfileOpensOnlyTheWorkerRoutes(t *testing.T) {
	caddy, err := exec.LookPath("caddy")
	if err != nil {
		if os.Getenv("FACTORY_REQUIRE_CADDY") == "1" {
			t.Fatal("caddy is required")
		}
		t.Skip("caddy is not installed")
	}
	const answer = "the Controller"
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		size, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			t.Errorf("read the request: %v", err)
		}
		fmt.Fprintf(w, "%s got %s with %d bytes", answer, r.RequestURI, size)
	}))
	defer controller.Close()
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "web-service.ingress.Caddyfile"))
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "Caddyfile")
	data = []byte(strings.ReplaceAll(string(data), "controller:8080", controller.Listener.Addr().String()))
	if err := os.WriteFile(config, data, 0o600); err != nil {
		t.Fatal(err)
	}

	// The test stands in for the Ingress, at 127.0.0.1.
	start := func(t *testing.T, settings ...string) func(method, uri, forwarded string, body []byte) (int, string) {
		t.Helper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_, port, _ := net.SplitHostPort(address)
		listener.Close()
		command := exec.Command(caddy, "run", "--config", config, "--adapter", "caddyfile")
		home := t.TempDir()
		command.Env = append([]string{"HOME=" + home, "XDG_DATA_HOME=" + home, "XDG_CONFIG_HOME=" + home, "FACTORY_UI_HOSTNAME=factory.example.com", "FACTORY_HTTP_PORT=" + port}, settings...)
		var log bytes.Buffer
		command.Stderr = &log
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = command.Process.Kill()
			_ = command.Wait()
			if t.Failed() {
				t.Logf("caddy: %s", log.String())
			}
		})
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if connection, err := net.Dial("tcp", address); err == nil {
				connection.Close()
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("caddy does not listen")
			}
		}
		return func(method, uri, forwarded string, body []byte) (int, string) {
			t.Helper()
			// By hand, because a Go client tidies the path.
			connection, err := net.Dial("tcp", address)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			_ = connection.SetDeadline(time.Now().Add(20 * time.Second))
			head := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: factory.example.com\r\nConnection: close\r\nContent-Length: %d\r\n", method, uri, len(body))
			if forwarded != "" {
				head += "X-Forwarded-For: " + forwarded + "\r\n"
			}
			if _, err := connection.Write(append([]byte(head+"\r\n"), body...)); err != nil {
				t.Fatal(err)
			}
			response, err := http.ReadResponse(bufio.NewReader(connection), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			text, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			return response.StatusCode, string(text)
		}
	}
	const probe, worker = "/v1/worker/probe", "192.168.1.20"
	const ingress, allowed = "FACTORY_INGRESS_ADDRESSES=127.0.0.1/32", "FACTORY_WORKER_ADDRESSES=" + worker + " fd00::/64"
	refuse := func(t *testing.T, code int, body, method, uri, forwarded string) {
		t.Helper()
		if code < 400 || strings.Contains(body, answer) {
			t.Errorf("%s %s for %q = %d %q, want a refusal", method, uri, forwarded, code, body)
		}
	}

	t.Run("open", func(t *testing.T) {
		send := start(t, ingress, allowed)
		for _, from := range []string{worker, "fd00::7", "203.0.113.9, " + worker} {
			if code, body := send("POST", probe, from, nil); code != 200 || body != answer+" got "+probe+" with 0 bytes" {
				t.Errorf("a Worker at %s gets %d %q", from, code, body)
			}
		}
		// The largest download, 8 MiB in base64.
		const size = 12 << 20
		download := "/v1/worker/attempts/00000000-0000-4000-8000-000000000000/download"
		if code, body := send("POST", download, worker, make([]byte, size)); code != 200 || !strings.HasSuffix(body, fmt.Sprintf(" %d bytes", size)) {
			t.Errorf("a large download gets %d %q", code, body)
		}
		// The Ingress adds the address it sees on the right. Whatever is left of it is a claim.
		for _, from := range []string{"", "192.168.1.21", worker + ", 192.168.1.21", worker + ", 203.0.113.9", "127.0.0.1", "nonsense"} {
			code, body := send("POST", probe, from, nil)
			refuse(t, code, body, "POST", probe, from)
			if code != 403 {
				t.Errorf("a Worker at %q gets %d, want 403", from, code)
			}
		}
		for _, uri := range []string{"/v1/jobs", "/V1/WORKER/probe", "/v1/worker/PROBE", "/v1/worker-sessions", "/v1/worker", "/v1/worker/", "/v1/worker/../jobs", "/v1/worker/%2e%2e/jobs", "/v1/worker/x/../../jobs", "/v1/worker/x%2f..%2f..%2fjobs", "/v1/jobs/../worker/probe", "//v1/worker/probe", probe + "?x=1", probe + "?", probe + ";x", "/healthz", "/readyz"} {
			for _, method := range []string{"GET", "POST"} {
				code, body := send(method, uri, worker, nil)
				refuse(t, code, body, method, uri, worker)
			}
		}
		for _, method := range []string{"GET", "PUT", "DELETE"} {
			code, body := send(method, probe, worker, nil)
			refuse(t, code, body, method, probe, worker)
		}
	})
	t.Run("nobody may say who the visitor is", func(t *testing.T) {
		send := start(t, "FACTORY_INGRESS_ADDRESSES=192.0.2.1/32", allowed)
		code, body := send("POST", probe, worker, nil)
		refuse(t, code, body, "POST", probe, worker)
	})
	for name, settings := range map[string][]string{"without the setting": {ingress}, "with an empty setting": {ingress, "FACTORY_WORKER_ADDRESSES="}} {
		t.Run(name, func(t *testing.T) {
			send := start(t, settings...)
			for _, from := range []string{"", worker, "127.0.0.1", "0.0.0.0", "10.0.0.1"} {
				code, body := send("POST", probe, from, nil)
				refuse(t, code, body, "POST", probe, from)
			}
		})
	}
}

// Caddy serves only the files its @asset matcher names and answers 404 for the
// rest, so every file the dashboard ships under /ui/assets/ must be listed there.
// The public Caddyfile is kept in step by the test above.
func TestCaddyfileServesEveryDashboardAsset(t *testing.T) {
	needDashboard(t)
	for _, name := range []string{"web-service.Caddyfile", "web-service.public.Caddyfile"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		var listed []string
		for _, line := range strings.Split(string(data), "\n") {
			if fields := strings.Fields(line); len(fields) > 2 && fields[0] == "@asset" && fields[1] == "path" {
				listed = fields[2:]
			}
		}
		entries, err := embedded.ReadDir("assets")
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			// index.html is served at /ui/ and sw.js at /ui/sw.js, each by its own route. README.md is not served.
			if entry.Name() == "index.html" || entry.Name() == "sw.js" || entry.Name() == "README.md" {
				continue
			}
			if !slices.Contains(listed, "/ui/assets/"+entry.Name()) {
				t.Errorf("%s @asset does not list /ui/assets/%s, so Caddy answers 404 for it", name, entry.Name())
			}
		}
	}
}

// Caddy answers every /ui/ path its static matchers do not name with 405 or 404,
// so each /ui/ path the controller's Go code serves must match @controller in
// every web service Caddyfile. The routes come from the /ui/ string literals in
// the web handler and the server mux, so a new route fails here until Caddy
// forwards it.
func TestCaddyfilesForwardEveryControllerRoute(t *testing.T) {
	matchers := func(name string) map[string][]string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", name))
		if err != nil {
			t.Fatal(err)
		}
		found := map[string][]string{}
		for _, line := range strings.Split(string(data), "\n") {
			if fields := strings.Fields(line); len(fields) > 2 && strings.HasPrefix(fields[0], "@") && fields[1] == "path" {
				found[fields[0]] = fields[2:]
			}
		}
		return found
	}
	// Caddy's path matcher is exact unless the pattern ends in *, which matches
	// the rest as a prefix.
	matches := func(patterns []string, path string) bool {
		for _, pattern := range patterns {
			if prefix, ok := strings.CutSuffix(pattern, "*"); ok && strings.HasPrefix(path, prefix) || pattern == path {
				return true
			}
		}
		return false
	}
	local := matchers("web-service.Caddyfile")
	var static []string
	for _, name := range []string{"@entry", "@index", "@worker", "@asset"} {
		static = append(static, local[name]...)
	}
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	sources = append(sources, filepath.Join("..", "server", "runtime", "runtime.go"))
	routes := map[string]bool{}
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), source, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
			literal, ok := node.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING {
				return true
			}
			value, err := strconv.Unquote(literal.Value)
			// Fragments are redirect targets, and /ui/api is only trimmed off /ui/api/ paths.
			// TestCaddyfileServesEveryDashboardAsset covers /ui/assets/.
			if err == nil && strings.HasPrefix(value, "/ui/") && !strings.Contains(value, "#") && value != "/ui/api" && !strings.HasPrefix(value, "/ui/assets/") && !matches(static, value) {
				routes[value] = true
			}
			return true
		})
	}
	for _, required := range []string{loginCodePath, signInFlowPrefix, "/ui/setup", "/ui/preview"} {
		if !routes[required] {
			t.Fatalf("found no %s literal in the Go sources; the route scan is broken", required)
		}
	}
	for _, name := range []string{"web-service.Caddyfile", "web-service.public.Caddyfile", "web-service.ingress.Caddyfile", "web-service.dev.Caddyfile"} {
		controller := matchers(name)["@controller"]
		if controller == nil {
			t.Fatalf("%s has no @controller path matcher", name)
		}
		for route := range routes {
			if !matches(controller, route) {
				t.Errorf("%s @controller does not match %s, which the controller serves", name, route)
			}
		}
	}
}
