package localstack

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	restserver "github.com/leehosanganson/factory/internal/server"
	restweb "github.com/leehosanganson/factory/internal/web"
)

const kubernetesDir = "../../deploy/kubernetes"

// The Kubernetes configs are the Compose ones, except that the database URL,
// which holds a password, comes from a mounted Secret.
func TestKubernetesConfigsMatchCompose(t *testing.T) {
	read := func(path string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(kubernetesDir, path))
		if err != nil {
			t.Fatal(err)
		}
		return decodeObject(t, data)
	}
	generated := func(config map[string]any) map[string]any {
		t.Helper()
		data, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		return decodeObject(t, data)
	}
	want := generated(controllerConfig("unused"))
	want["persistence"] = map[string]any{"backend": "postgres", "dsn_file": "/etc/factory/database-url"}
	if got := read("base/server.json"); !reflect.DeepEqual(got, want) {
		t.Errorf("base/server.json = %v, want %v", got, want)
	}
	if got, want := read("overlays/example/remote-worker.json"), generated(remoteWorkerConfig([]string{"claude"})); !reflect.DeepEqual(got, want) {
		t.Errorf("overlays/example/remote-worker.json = %v, want %v", got, want)
	}
	if _, err := restserver.LoadRemoteWorkerConfig(filepath.Join(kubernetesDir, "overlays/example/remote-worker.json")); err != nil {
		t.Errorf("Worker rejects overlays/example/remote-worker.json: %v", err)
	}
}

// The guide lists every agent's profile for people to copy.
func TestKubernetesGuideListsEveryAgent(t *testing.T) {
	var listed map[string]any
	for _, block := range guideBlocks(t, "../../docs/guides/kubernetes.md", "json") {
		listed, _ = decodeObject(t, []byte("{"+block+"}"))["harness_profiles"].(map[string]any)
	}
	agents, err := parseHarnessList("all")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(remoteWorkerConfig(agents)["harness_profiles"])
	if err != nil {
		t.Fatal(err)
	}
	if want := decodeObject(t, data); !reflect.DeepEqual(listed, want) {
		t.Errorf("guide lists %v, want %v", listed, want)
	}
}

// Factory must accept every secret that the guide's commands make.
func TestKubernetesGuideMakesUsableSecrets(t *testing.T) {
	secrets := filepath.Join(guideSecrets(t, t.TempDir()), "secrets")
	path := func(name string) string { return filepath.Join(secrets, name) }
	if _, err := restserver.LoadAPIKey(path("api-key")); err != nil {
		t.Errorf("api-key: %v", err)
	}
	if _, err := restserver.LoadModelKeySecret(path("model-key-secret")); err != nil {
		t.Errorf("model-key-secret: %v", err)
	}
	if _, err := restserver.LoadRemoteWorkerSecret(path("remote-worker-secret")); err != nil {
		t.Errorf("remote-worker-secret: %v", err)
	}
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(path(name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	dsn, err := restserver.LoadPostgresDSN(path("database-url"))
	if want := "postgres://factory:" + read("postgres-password") + "@postgres:5432/factory?sslmode=disable"; err != nil || dsn != want {
		t.Errorf("database-url = %q, %v; want %q", dsn, err, want)
	}
	if err := restweb.ValidateOwnerName(read("admin-username")); err != nil {
		t.Errorf("admin-username: %v", err)
	}
	if password := read("admin-password"); len(password) < 16 {
		t.Errorf("admin-password has %d characters, want at least 16", len(password))
	}
	// The Pod mounts these files in /etc/factory.
	server, err := os.ReadFile(filepath.Join(kubernetesDir, "base/server.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path("server.json"), []byte(strings.ReplaceAll(string(server), "/etc/factory", secrets)), 0o600); err != nil {
		t.Fatal(err)
	}
	config, err := restserver.LoadControlPlaneConfig(path("server.json"))
	if err != nil {
		t.Fatalf("Controller rejects base/server.json: %v", err)
	}
	if config.Persistence.DSN != dsn {
		t.Error("the Controller does not read its database URL from database-url")
	}
	if _, err := restserver.LoadPrincipalResolver(config); err != nil {
		t.Errorf("operator-verifier.json: %v", err)
	}
}

// The Worker's start-up script makes private folders and one Git repository, and
// leaves both alone on the next start.
func TestKubernetesWorkerPreparesItsVolumeOnce(t *testing.T) {
	script, err := os.ReadFile(filepath.Join(kubernetesDir, "base/worker-prepare.sh"))
	if err != nil {
		t.Fatal(err)
	}
	volume := t.TempDir()
	prepare := func() string {
		t.Helper()
		command := exec.Command("sh", "-c", strings.ReplaceAll(string(script), "/var/lib/factory", volume))
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("worker-prepare.sh: %v\n%s", err, output)
		}
		log, err := exec.Command("git", "-C", filepath.Join(volume, "checkouts/local"), "log", "--format=%H %an %s", "main").Output()
		if err != nil {
			t.Fatalf("read the first commit: %v", err)
		}
		return string(log)
	}
	first := prepare()
	if !strings.HasSuffix(first, " Factory Initial commit\n") || strings.Count(first, "\n") != 1 {
		t.Errorf("git log = %q, want one initial commit", first)
	}
	for _, name := range []string{"state", "pi", "claude", "projects", "checkouts", "checkouts/local"} {
		info, err := os.Stat(filepath.Join(volume, name))
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: %v, %v; want mode 0700", name, info, err)
		}
	}
	if second := prepare(); second != first {
		t.Errorf("a second start changed the repository: %q, want %q", second, first)
	}
}

// Renders the example overlay with kubectl kustomize, which contacts no cluster,
// and checks what is easy to loosen by accident. `make kubernetes-check` fails
// instead of skipping when kubectl is missing.
func TestKubernetesManifests(t *testing.T) {
	requireKubectl(t)
	root := t.TempDir()
	// Not your own overlays next to the example: they hold real secrets.
	for _, dir := range []string{"base", "components", "overlays/example"} {
		if err := os.CopyFS(filepath.Join(root, dir), os.DirFS(filepath.Join(kubernetesDir, dir))); err != nil {
			t.Fatal(err)
		}
	}
	example := filepath.Join(root, "overlays", "example")
	if _, err := os.Stat(filepath.Join(example, "secrets")); err == nil {
		t.Fatal("overlays/example/secrets exists; keep your own secrets in a copy of the example")
	}
	guideSecrets(t, example)
	rewrite(t, filepath.Join(example, "settings.env"), `(?m)^FACTORY_VERSION=.*$`, "FACTORY_VERSION=v9.8.7")
	rewrite(t, filepath.Join(example, "settings.env"), `(?m)^FACTORY_UI_HOSTNAME=.*$`, "FACTORY_UI_HOSTNAME=check.example.com")

	base, all := kustomize(t, filepath.Join(root, "base")), kustomize(t, example)
	rewrite(t, filepath.Join(example, "kustomization.yaml"), `(?m)^components:\n(  .*\n)+`, "")
	external := kustomize(t, example)
	if strings.Contains(external, "image: postgres") {
		t.Error("PostgreSQL remains without its component")
	}
	backup, err := os.ReadFile(filepath.Join(kubernetesDir, "backup-pods.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for name, output := range map[string]string{"base": base, "example": all, "example without postgres": external, "backup-pods.yaml": string(backup)} {
		checkPods(t, name, output)
	}

	object := func(kind, name string) string {
		t.Helper()
		for _, document := range strings.Split(all, "\n---\n") {
			document = "\n" + document + "\n"
			if strings.Contains(document, "\nkind: "+kind+"\n") && strings.Contains(document, "\n  name: "+name+"\n") {
				return document
			}
		}
		t.Fatalf("no %s %s", kind, name)
		return ""
	}
	for _, workload := range [][2]string{{"Deployment", "controller"}, {"Deployment", "worker"}, {"StatefulSet", "postgres"}} {
		// Without it, a restart opens private files to the group, and Factory and PostgreSQL refuse them.
		wantCount(t, workload[1], object(workload[0], workload[1]), `fsGroupChangePolicy: OnRootMismatch`, 1)
	}
	for _, name := range []string{"controller", "worker"} {
		wantCount(t, name, object("Deployment", name), `(?m)^    type: Recreate$`, 1)
	}
	wantCount(t, "example", all, `(?m)^ +add:$`, 1)
	wantCount(t, "ui", object("Deployment", "ui"), `add:\n +- NET_BIND_SERVICE\n +drop:`, 1)
	wantCount(t, "example", all, `image: ghcr\.io/leehosanganson/factory-(controller|worker|ui):v9\.8\.7\n`, 4)
	wantCount(t, "ingress", object("Ingress", "factory"), `check\.example\.com`, 2)
	wantCount(t, "ui service", object("Service", "ui"), `type: ClusterIP`, 1)

	// A name kustomize does not know keeps no hash suffix, and its Pod never starts.
	references := regexp.MustCompile(`(?:configMap|secret|configMapKeyRef|secretKeyRef):\n(?: +(?:key|defaultMode): .*\n)* +(?:name|secretName): (\S+)`).FindAllStringSubmatch(all, -1)
	if len(references) < 10 {
		t.Errorf("found %d ConfigMap and Secret references, want at least 10", len(references))
	}
	for _, reference := range references {
		if !strings.Contains(all, "\n  name: "+reference[1]+"\n") {
			t.Errorf("a Pod uses %s, which the example does not make", reference[1])
		}
	}

	controller := object("Deployment", "controller")
	wantCount(t, "controller", controller, `name: FACTORY_PUBLIC\n +value: "1"`, 1)
	wantCount(t, "controller", controller, `name: FACTORY_WEB_FRONT_HOST\n +value: ui-pods`, 1)
	// The first two would relax sign-in for a local browser; the last is a password in plain text.
	wantCount(t, "controller", controller, `(?m)name: FACTORY_(UI_BIND|SIGN_IN|ADMIN_PASSWORD)$`, 0)
	wantCount(t, "worker", object("Deployment", "worker"), `factory-(controller|postgres)-`, 0)

	peers := func(policy string) []string {
		var names []string
		for _, match := range regexp.MustCompile(`app\.kubernetes\.io/name: (\S+)`).FindAllStringSubmatch(object("NetworkPolicy", policy), -1) {
			names = append(names, match[1])
		}
		return names
	}
	// kustomize sorts fields, so the policy's own Pod comes last.
	for policy, want := range map[string][]string{
		"postgres":   {"controller", "postgres"},
		"worker":     {"controller", "worker"},
		"controller": {"ui", "worker", "controller"},
		"ui":         {"controller", "ui"},
	} {
		if got := peers(policy); !reflect.DeepEqual(got, want) {
			t.Errorf("network policy %s names Pods %v, want %v", policy, got, want)
		}
	}
	for _, private := range []string{"10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16"} {
		wantCount(t, "worker policy", object("NetworkPolicy", "worker"), `(?m)^        - `+regexp.QuoteMeta(private)+`$`, 1)
	}
	wantCount(t, "ui policy", object("NetworkPolicy", "ui"), `key: app\.kubernetes\.io/part-of\n +operator: NotIn\n +values:\n +- factory\n`, 1)
	wantCount(t, "default policy", object("NetworkPolicy", "factory-deny-ingress"), `podSelector:\n    matchLabels:\n      app\.kubernetes\.io/part-of: factory\n  policyTypes:\n  - Ingress\n`, 1)
	wantCount(t, "example", all, `(?m)^        app\.kubernetes\.io/part-of: factory$`, 4)
}

// With the outside-worker component no Worker runs in the cluster, nothing is
// left of it, and only the UI, which checks the Worker's address, reaches the Controller.
func TestKubernetesOutsideWorker(t *testing.T) {
	requireKubectl(t)
	root := t.TempDir()
	for _, dir := range []string{"base", "components", "overlays/example"} {
		if err := os.CopyFS(filepath.Join(root, dir), os.DirFS(filepath.Join(kubernetesDir, dir))); err != nil {
			t.Fatal(err)
		}
	}
	example := filepath.Join(root, "overlays", "example")
	guideSecrets(t, example)
	// The example has both lines ready to uncomment, as the guide says.
	const component, setting = "../../components/outside-worker", "FACTORY_WORKER_ADDRESSES"
	inside := kustomize(t, example)
	wantCount(t, "example", inside, setting, 0)
	rewrite(t, filepath.Join(example, "kustomization.yaml"), `(?m)^  # - `+component+`$`, "  - "+component)
	rewrite(t, filepath.Join(example, "settings.env"), `(?m)^# `+setting+`=.*$`, setting+"=192.168.1.20 fd00::20")
	outside := kustomize(t, example)
	checkPods(t, "outside worker", outside)

	wantCount(t, "example", inside, `(?m)^  name: (worker|worker-data|factory-worker-prepare-\w+)$`, 4)
	wantCount(t, "outside worker", outside, `(?m)^  name: (worker|worker-data|factory-worker-prepare-\w+)$`, 0)
	wantCount(t, "outside worker", outside, `factory-worker:|claimName: worker-data|app\.kubernetes\.io/name: worker`, 0)
	// The Controller still checks the secret.
	wantCount(t, "outside worker", outside, `(?m)^          secretName: factory-worker-\w+$`, 1)
	wantCount(t, "outside worker", outside, `(?m)^  `+setting+`: 192\.168\.1\.20 fd00::20$`, 1)
	wantCount(t, "outside worker", outside, `(?m)^        - name: `+setting+`\n          valueFrom:\n            configMapKeyRef:\n              key: `+setting+`\n              name: factory-settings-\w+$`, 1)
	wantCount(t, "outside worker", outside, `(?m)^  - from:\n    - podSelector:\n        matchLabels:\n          app\.kubernetes\.io/name: ui\n    ports:\n    - port: 8080\n  podSelector:\n    matchLabels:\n      app\.kubernetes\.io/name: controller$`, 1)
}

// The guide's GitOps folder has no secret files. It must render, and every Pod
// must look for a Secret under exactly the name and keys the guide lists.
func TestKubernetesGuideUsesYourOwnSecrets(t *testing.T) {
	requireKubectl(t)
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(kubernetesDir)); err != nil {
		t.Fatal(err)
	}
	example := filepath.Join(root, "overlays", "example")
	var references, external string
	for _, block := range guideBlocks(t, "../../docs/guides/kubernetes-options.md", "yaml") {
		switch {
		case strings.HasPrefix(block, "resources:"):
			references = strings.NewReplacer("https://github.com/leehosanganson/factory//deploy/kubernetes/", "../../", "?ref=COMMIT", "").Replace(block)
		case strings.Contains(block, "kind: ExternalSecret"):
			external = block
		}
	}
	if references == "" || external == "" {
		t.Fatal("the guide has no GitOps example")
	}
	file := filepath.Join(example, "kustomization.yaml")
	rewrite(t, file, `(?m)^resources:\n(  .*\n)+components:\n(  .*\n)+`, references)
	rewrite(t, file, `(?m)^secretGenerator:\n(  .*\n)+`, "")
	if err := os.WriteFile(filepath.Join(example, "secrets.yaml"), []byte(external), 0o600); err != nil {
		t.Fatal(err)
	}
	output := kustomize(t, example)
	checkPods(t, "GitOps example", output)
	wantCount(t, "GitOps example", output, `(?m)^kind: Secret$`, 0)
	wantCount(t, "GitOps example", output, `(?m)^kind: ExternalSecret\nmetadata:\n(  .*\n)*  name: factory-controller\n  namespace: factory$`, 1)

	names := map[string]bool{}
	for _, match := range regexp.MustCompile(`(?:secret|secretKeyRef):\n(?: +(?:key|defaultMode): .*\n)* +(?:name|secretName): (\S+)`).FindAllStringSubmatch(output, -1) {
		names[match[1]] = true
	}
	guide, err := os.ReadFile("../../docs/guides/kubernetes-options.md")
	if err != nil {
		t.Fatal(err)
	}
	generator, err := os.ReadFile(filepath.Join(kubernetesDir, "overlays/example/kustomization.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	var keys, files []string
	for _, row := range regexp.MustCompile("(?m)^\\| `(factory-[a-z]+)` \\| (`.*`)").FindAllStringSubmatch(string(guide), -1) {
		listed[row[1]] = true
		for _, key := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(row[2], -1) {
			keys = append(keys, key[1])
		}
	}
	for _, file := range regexp.MustCompile(`secrets/([a-z][\w.-]+)`).FindAllStringSubmatch(string(generator), -1) {
		files = append(files, file[1])
	}
	if !reflect.DeepEqual(keys, files) {
		t.Errorf("the guide lists the keys %v, the example makes %v", keys, files)
	}
	if !reflect.DeepEqual(names, listed) || len(names) != 3 {
		t.Errorf("the Pods use %v, the guide lists %v", names, listed)
	}
}

func requireKubectl(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("kubectl"); err != nil {
		if os.Getenv("FACTORY_REQUIRE_KUBECTL") == "1" {
			t.Fatal("kubectl is required")
		}
		t.Skip("kubectl is not installed")
	}
}

func checkPods(t *testing.T, name, output string) {
	t.Helper()
	pods := len(regexp.MustCompile(`(?m)^kind: (Deployment|StatefulSet|DaemonSet|Job|CronJob|Pod)$`).FindAllString(output, -1))
	containers := len(regexp.MustCompile(`(?m)^ +(- )?image: `).FindAllString(output, -1))
	if pods == 0 || containers < pods {
		t.Fatalf("%s has %d Pods and %d containers", name, pods, containers)
	}
	for _, setting := range []string{"automountServiceAccountToken: false", "enableServiceLinks: false", "runAsNonRoot: true", "fsGroup: \\d+", "type: RuntimeDefault"} {
		wantCount(t, name, output, `(?m)^ +`+setting+`$`, pods)
	}
	for _, setting := range []string{"allowPrivilegeEscalation: false", "readOnlyRootFilesystem: true", `drop:(\n +- ALL| \[ALL\])`, `requests:\n +cpu: \S+\n +memory: \S+`} {
		wantCount(t, name, output, `(?m)^ +`+setting+`$`, containers)
	}
	wantCount(t, name, output, `docker\.sock|hostPath:|hostNetwork:|hostPID:|hostIPC:|hostPort:|privileged: true|type: (NodePort|LoadBalancer)|(?m:image: (.*:latest|[^:]*)$)`, 0)
}

func wantCount(t *testing.T, name, text, pattern string, want int) {
	t.Helper()
	if got := len(regexp.MustCompile(pattern).FindAllString(text, -1)); got != want {
		t.Errorf("%s: %d matches of %s, want %d", name, got, pattern, want)
	}
}

func kustomize(t *testing.T, dir string) string {
	t.Helper()
	command := exec.Command("kubectl", "kustomize", dir)
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		t.Fatalf("kubectl kustomize %s: %v\n%s", dir, err, stderr.String())
	}
	return string(output)
}

func rewrite(t *testing.T, path, pattern, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	expression := regexp.MustCompile(pattern)
	if !expression.Match(data) {
		t.Fatalf("%s has no match for %s", path, pattern)
	}
	if err := os.WriteFile(path, expression.ReplaceAll(data, []byte(replacement)), 0o600); err != nil {
		t.Fatal(err)
	}
}

// guideSecrets runs the guide's own commands for making the secrets in dir.
func guideSecrets(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("openssl"); err != nil {
		if os.Getenv("FACTORY_REQUIRE_KUBECTL") == "1" {
			t.Fatal("openssl is not installed")
		}
		t.Skip("openssl is not installed")
	}
	for _, block := range guideBlocks(t, "../../docs/guides/kubernetes.md", "sh") {
		if strings.Contains(block, "mkdir secrets") {
			command := exec.Command("sh", "-c", block)
			command.Dir = dir
			if output, err := command.CombinedOutput(); err != nil {
				t.Fatalf("the guide's secret commands: %v\n%s", err, output)
			}
			return dir
		}
	}
	t.Fatal("the guide has no commands for making the secrets")
	return ""
}

func guideBlocks(t *testing.T, page, language string) []string {
	t.Helper()
	data, err := os.ReadFile(page)
	if err != nil {
		t.Fatal(err)
	}
	var blocks []string
	for _, match := range regexp.MustCompile("(?ms)^```"+language+"\n(.*?)^```$").FindAllStringSubmatch(string(data), -1) {
		blocks = append(blocks, match[1])
	}
	return blocks
}

func decodeObject(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatal(err)
	}
	return object
}
