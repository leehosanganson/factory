// Package workerfolder keeps the descriptions in workers/ true. It compares each worker.json with the files that
// Factory builds its Workers from and, where an image is at hand, with the image itself.
package workerfolder

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/leehosanganson/factory/workers"
)

const root = "../.."

// Short names for the types of the descriptions, which the program itself reads too.
type (
	description = workers.Description
	system      = workers.System
	image       = workers.Image
)

var folders = workers.Folders

func TestTableMatchesDescriptions(t *testing.T) {
	path := filepath.Join(root, "workers", "README.md")
	page := read(t, "workers", "README.md")
	want, err := withTable(page, table(load(t)))
	if err != nil {
		t.Fatal(err)
	}
	if page == want {
		return
	}
	if os.Getenv("FACTORY_WRITE_WORKERS_TABLE") == "1" {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Errorf("the table in workers/README.md is not what the descriptions give. Run make workers-table. Want:\n%s", table(load(t)))
}

// Every folder has a description and a page, and each page names the exact versions of its description.
func TestEachWorkerHasADescriptionAndAPage(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join(root, "workers"))
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, entry := range entries {
		if entry.IsDir() {
			found = append(found, entry.Name())
		}
	}
	if want := slices.Sorted(slices.Values(folders)); !slices.Equal(found, want) {
		t.Errorf("workers/ has the folders %v, and this test knows %v", found, want)
	}
	for i, worker := range load(t) {
		page := read(t, "workers", folders[i], "README.md")
		for _, problem := range pageProblems(worker, page) {
			t.Errorf("workers/%[1]s/README.md %[2]s. To fix it, make that page agree with workers/%[1]s/worker.json", folders[i], problem)
		}
	}
}

func TestDescriptionsMatchTheFilesTheyComeFrom(t *testing.T) {
	sources := readSources(t)
	for i, worker := range load(t) {
		for _, problem := range compareFiles(worker, sources) {
			t.Errorf("workers/%s/worker.json: %s. %s", folders[i], problem, howToFix(folders[i]))
		}
	}
}

// howToFix is for someone who never saw this folder, such as the reader of a failed Dependabot pull request.
func howToFix(folder string) string {
	return fmt.Sprintf("To fix it, correct workers/%[1]s/worker.json and workers/%[1]s/README.md, then run: make workers-table", folder)
}

// A more exact number would become false without a change in this repository.
func TestVersionsAreNoMoreExactThanTheyStay(t *testing.T) {
	for i, worker := range load(t) {
		for _, image := range worker.Images {
			for name, version := range image.Tools {
				want := 2
				if name == "node" || name == "docker-cli" {
					want = 1
				}
				if got := len(strings.Split(version, ".")); got != want {
					t.Errorf("workers/%s/worker.json, image %s: %s %s has %d numbers, and must have %d. %s", folders[i], image.Name, name, version, got, want, howToFix(folders[i]))
				}
			}
		}
	}
}

// The program compares an agent of your own with these numbers, and a run with these roles.
func TestEveryDescriptionSaysWhatItAccepts(t *testing.T) {
	list := load(t)
	pinned := list[slices.Index(folders, "standard")].Agents
	for i, worker := range list {
		for _, problem := range acceptProblems(worker, pinned) {
			t.Errorf("workers/%s/worker.json: %s", folders[i], problem)
		}
	}
	if linux, mac := list[slices.Index(folders, "linux")].Accepts, list[slices.Index(folders, "mac")].Accepts; !maps.Equal(linux, mac) {
		t.Errorf("Linux accepts %v and Mac %v, and the same Worker program runs on both", linux, mac)
	}
}

// acceptProblems names what is wrong with the version, the roles and the accepted agents of a description.
func acceptProblems(worker description, pinned map[string]string) []string {
	var problems []string
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(worker.Version) {
		problems = append(problems, fmt.Sprintf("version is %q, and must be three numbers", worker.Version))
	}
	// A Worker with the Docker sandbox gets no check step: see Factory-Ticket-Steps in internal/worker/runtime.
	roles := []string{"build", "check"}
	if worker.Sandbox.EachJob == "yes" {
		roles = roles[:1]
	}
	if !slices.Equal(worker.Roles, roles) {
		problems = append(problems, fmt.Sprintf("roles are %v, and the Worker can take %v", worker.Roles, roles))
	}
	if worker.Skills == nil {
		problems = append(problems, "skills is missing")
	}
	if worker.Packages != "own" {
		if worker.Accepts != nil {
			problems = append(problems, "accepts is for your own packages; an image has the exact versions in agents")
		}
		return problems
	}
	if len(worker.Accepts) != len(workers.Agents) {
		problems = append(problems, fmt.Sprintf("accepts has %d agents, and Factory knows %d", len(worker.Accepts), len(workers.Agents)))
	}
	for _, agent := range workers.Agents {
		lowest := worker.Accepts[agent.Name]
		if found := versionNumber.FindStringSubmatch(lowest); found == nil || found[1] != lowest {
			problems = append(problems, fmt.Sprintf("accepts %s %q, which is no version", agent.Name, lowest))
		} else if workers.Older(pinned[agent.Name], lowest) {
			problems = append(problems, fmt.Sprintf("accepts %s from %s, and the images have only %s", agent.Name, lowest, pinned[agent.Name]))
		}
	}
	return problems
}

func TestWorkersWithoutImagesMatchTheNixFiles(t *testing.T) {
	flake, common := read(t, "flake.nix"), read(t, "nix", "common.nix")
	path := between(common, "workerPath =", "++")
	for folder, module := range map[string]string{"linux": "nixos-module.nix", "mac": "darwin-module.nix"} {
		worker := load(t)[slices.Index(folders, folder)]
		nix := read(t, "nix", module)
		suffix := map[string]string{"linux": "linux", "mac": "darwin"}[folder]
		var processors []string
		for _, match := range regexp.MustCompile(`"(x86_64|aarch64)-`+suffix+`"`).FindAllStringSubmatch(between(flake, "systems = [", "];"), -1) {
			processors = append(processors, map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[match[1]])
		}
		if !slices.Equal(worker.Processors, processors) {
			t.Errorf("%s: worker.json says processors %v, flake.nix has %v", folder, worker.Processors, processors)
		}
		var tools []string
		for _, match := range regexp.MustCompile(`pkgs\.([a-z-]+)`).FindAllStringSubmatch(path, -1) {
			tools = append(tools, match[1])
		}
		if !slices.Equal(worker.Tools, tools) {
			t.Errorf("%s: worker.json says tools %v, nix/common.nix always adds %v", folder, worker.Tools, tools)
		}
		if got := quoted(between(nix, "    user = mkOption {", "description"), "default = "); got != worker.User {
			t.Errorf("%s: worker.json says user %q, nix/%s makes %q", folder, worker.User, module, got)
		}
	}
}

// The setup files decide which image runs the agents and whether each job has a sandbox. nix/tests/module-eval.nix
// checks the sandbox of the other two Workers.
func TestImageWorkersMatchTheirSetupFiles(t *testing.T) {
	standard, kubernetes := load(t)[slices.Index(folders, "standard")], load(t)[slices.Index(folders, "kubernetes")]
	compose := read(t, "deploy", "compose", "compose.yaml")
	for _, image := range standard.Images {
		if !strings.Contains(compose, "/"+image.Name+":") {
			t.Errorf("standard: deploy/compose/compose.yaml does not use the image %s", image.Name)
		}
	}
	sandbox, agentImage := composeAgents(compose)
	for _, problem := range compareSetup(standard, sandbox, agentImage) {
		t.Errorf("workers/standard/worker.json: %s in deploy/compose/compose.yaml. %s", problem, howToFix("standard"))
	}

	manifest := read(t, "deploy", "kubernetes", "base", "worker.yaml")
	for _, image := range kubernetes.Images {
		user, _, _ := strings.Cut(image.User, ":")
		if !strings.Contains(manifest, "/"+image.Name+":") || !strings.Contains(manifest, "runAsUser: "+user+"\n") {
			t.Errorf("kubernetes: deploy/kubernetes/base/worker.yaml does not run %s as user %s", image.Name, user)
		}
	}
	if strings.Contains(read(t, "deploy", "kubernetes", "overlays", "example", "remote-worker.json"), "sandbox") {
		t.Error("kubernetes: remote-worker.json sets a sandbox, and this test and workers/kubernetes say that there is none")
	}
	for _, problem := range compareSetup(kubernetes, "no", imageOf(between(manifest, "- name: worker\n", "command:"), "image")) {
		t.Errorf("workers/kubernetes/worker.json: %s in deploy/kubernetes/base/worker.yaml. %s", problem, howToFix("kubernetes"))
	}
}

// composeAgents follows what factory compose prepare does: FACTORY_SANDBOX_IMAGE turns the sandbox on and names its
// image, and prepare stops without it. The tests in internal/localstack cover the Worker settings that it writes.
func composeAgents(compose string) (sandbox, image string) {
	if image := imageOf(between(compose, "\n  prepare:\n", "\n\n"), "FACTORY_SANDBOX_IMAGE"); image != "" {
		return "yes", image
	}
	return "no", ""
}

// imageOf gives the name of the image in a YAML setting, without its registry and version.
func imageOf(text, setting string) string {
	match := regexp.MustCompile(`(?m)^ +` + setting + `: \S*/([a-z-]+):\S+$`).FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	return match[1]
}

// compareSetup names each difference between a description and how the setup runs agents.
func compareSetup(worker description, sandbox, agentImage string) []string {
	var problems []string
	if worker.Sandbox.EachJob != sandbox {
		problems = append(problems, fmt.Sprintf("sandbox.each_job is %q in worker.json and %q", worker.Sandbox.EachJob, sandbox))
	}
	var said []string
	for _, image := range worker.Images {
		if image.RunsAgents {
			said = append(said, image.Name)
		}
	}
	if !slices.Equal(said, []string{agentImage}) {
		problems = append(problems, fmt.Sprintf("runs_agents is true for %q in worker.json, and agents run only in %q", said, agentImage))
	}
	return problems
}

// FACTORY_TEST_WORKER_IMAGES names images that are already on this computer, as name=reference with spaces between.
func TestImagesMatchTheirDescriptions(t *testing.T) {
	named := strings.Fields(os.Getenv("FACTORY_TEST_WORKER_IMAGES"))
	if len(named) == 0 {
		t.Skip("set FACTORY_TEST_WORKER_IMAGES, or run make workers-image-check")
	}
	list := load(t)
	for _, pair := range named {
		name, reference, ok := strings.Cut(pair, "=")
		if !ok {
			t.Fatalf("%q must be name=reference", pair)
		}
		real := inspect(t, reference)
		described := false
		for i, worker := range list {
			for _, image := range worker.Images {
				if image.Name != name {
					continue
				}
				described = true
				problems := compareImage(worker, image, real)
				for _, problem := range problems {
					t.Errorf("workers/%s/worker.json, image %s: %s. %s. If worker.json is right, the image is old: build it again", folders[i], name, problem, howToFix(folders[i]))
				}
				if len(problems) == 0 {
					t.Logf("workers/%s/worker.json is true for %s (%s, %s %s)", folders[i], name, real.processor, real.system, real.systemVersion)
				}
			}
		}
		if !described {
			t.Errorf("no description in workers/ names the image %s", name)
		}
	}
}

// sources are the parts of the repository that decide what is in an image.
type sources struct {
	dockerfile, agentPackages, imagesWorkflow string
}

func readSources(t *testing.T) sources {
	return sources{read(t, "Dockerfile"), read(t, "agent-tools", "package.json"), read(t, ".github", "workflows", "images.yml")}
}

// compareFiles names each difference between a description and the files its images are built from.
func compareFiles(worker description, from sources) []string {
	var problems []string
	differ := func(what, said, real, file string) {
		if said != real {
			problems = append(problems, fmt.Sprintf("%s is %q in worker.json and %q in %s", what, said, real, file))
		}
	}
	if len(worker.Images) == 0 {
		return nil
	}
	var manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal([]byte(from.agentPackages), &manifest); err != nil {
		return []string{"agent-tools/package.json: " + err.Error()}
	}
	for _, agent := range workers.Agents {
		differ("the version of "+agent.Name, worker.Agents[agent.Name], manifest.Dependencies[agent.Package], "agent-tools/package.json")
	}
	if len(worker.Agents) != len(manifest.Dependencies) || len(workers.Agents) != len(manifest.Dependencies) {
		problems = append(problems, fmt.Sprintf("it lists %d agents, agent-tools/package.json has %d and this test knows %d", len(worker.Agents), len(manifest.Dependencies), len(workers.Agents)))
	}
	var processors []string
	for _, match := range regexp.MustCompile(`(?m)^ +- arch: (\S+)$`).FindAllStringSubmatch(from.imagesWorkflow, -1) {
		processors = append(processors, match[1])
	}
	differ("the list of processors", strings.Join(worker.Processors, " "), strings.Join(processors, " "), ".github/workflows/images.yml")
	for _, image := range worker.Images {
		if !regexp.MustCompile(`- name: ` + image.Name + `\n +target: ` + image.Target + `\n`).MatchString(from.imagesWorkflow) {
			problems = append(problems, fmt.Sprintf(".github/workflows/images.yml does not publish %s from the target %s", image.Name, image.Target))
		}
		base, packages, user := stage(from.dockerfile, image.Target)
		differ("the base of "+image.Name, image.Base, base, "Dockerfile")
		differ("the user of "+image.Name, image.User, user, "Dockerfile")
		if image.Name == "factory-sandbox-agent" {
			var agents []string
			for _, agent := range workers.Agents {
				agents = append(agents, agent.Command+"="+worker.Agents[agent.Name])
			}
			slices.Sort(agents)
			label := ""
			if match := regexp.MustCompile(`(?m)^LABEL factory\.agents="(.*)"$`).FindStringSubmatch(between(from.dockerfile, " AS "+image.Target+"\n", "\nFROM ")); match != nil {
				label = match[1]
			}
			differ("the label factory.agents of "+image.Name, strings.Join(agents, " "), label, "Dockerfile")
		}
		said := slices.DeleteFunc(slices.Sorted(maps.Keys(image.Tools)), func(tool string) bool { return tool == "node" })
		slices.Sort(packages)
		differ("the list of tools of "+image.Name, strings.Join(said, " "), strings.Join(packages, " "), "Dockerfile")
		if node := regexp.MustCompile(`^node:(\d+)`).FindStringSubmatch(base); node != nil {
			differ("the version of node in "+image.Name, image.Tools["node"], node[1], "Dockerfile")
		}
		if alpine := regexp.MustCompile(`-alpine(\d+\.\d+)$`).FindStringSubmatch(base); alpine != nil {
			differ("the version of "+worker.System.Name, worker.System.Version, alpine[1], "Dockerfile")
		} else {
			problems = append(problems, fmt.Sprintf("the base %q of %s in Dockerfile does not end with an Alpine version, such as -alpine3.25, so it would change by itself: add that in Dockerfile first", base, image.Name))
		}
	}
	return problems
}

// stage follows a build target to its first image, with the packages it adds and the user it ends with.
func stage(dockerfile, target string) (base string, packages []string, user string) {
	dockerfile = strings.ReplaceAll(dockerfile, "\\\n", " ")
	match := regexp.MustCompile(`(?ms)^FROM (?:--platform=\S+ )?(\S+) AS ` + regexp.QuoteMeta(target) + `$(.*?)(?:^FROM |\z)`).FindStringSubmatch(dockerfile)
	if match == nil {
		return "", nil, ""
	}
	base = match[1]
	if regexp.MustCompile(`(?m)^FROM .* AS ` + regexp.QuoteMeta(base) + `$`).MatchString(dockerfile) {
		base, packages, user = stage(dockerfile, base)
	}
	for _, line := range strings.Split(match[2], "\n") {
		if name, ok := strings.CutPrefix(line, "USER "); ok {
			user = strings.TrimSpace(name)
		}
		if !strings.HasPrefix(line, "RUN ") {
			continue
		}
		for _, added := range regexp.MustCompile(`apk add ([^&;|]*)`).FindAllStringSubmatch(line, -1) {
			for _, word := range strings.Fields(added[1]) {
				if !strings.HasPrefix(word, "-") {
					packages = append(packages, word)
				}
			}
		}
	}
	return base, packages, user
}

// facts are what a real image says about itself.
type facts struct {
	system, systemVersion, processor, user string
	// versions maps a command to its version, or to what went wrong when it gave none.
	versions map[string]string
}

// compareImage names each difference between a description and a real image.
func compareImage(worker description, image image, real facts) []string {
	var problems []string
	if worker.System.Name != real.system || !sameVersion(worker.System.Version, real.systemVersion) {
		problems = append(problems, fmt.Sprintf("the system is %s %s in worker.json and %s %s in the image", worker.System.Name, worker.System.Version, real.system, real.systemVersion))
	}
	if !slices.Contains(worker.Processors, real.processor) {
		problems = append(problems, fmt.Sprintf("the image is for %s, which is not in the list %v", real.processor, worker.Processors))
	}
	if image.User != real.user {
		problems = append(problems, fmt.Sprintf("the user is %q in worker.json and %q in the image", image.User, real.user))
	}
	version := func(name, command, said string) {
		if got := real.versions[command]; !sameVersion(said, got) {
			if got == "" {
				got = "missing"
			}
			problems = append(problems, fmt.Sprintf("%s is %s in worker.json and %s in the image", name, said, got))
		}
	}
	for _, agent := range workers.Agents {
		if said := worker.Agents[agent.Name]; said != "" {
			version(agent.Name, agent.Command, said)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(image.Tools)) {
		version(name, workers.ToolCommand(name), image.Tools[name])
	}
	return problems
}

// sameVersion accepts a description that leaves out the last numbers: 2.52 is true for 2.52.1 and not for 2.5.
func sameVersion(said, real string) bool {
	return said != "" && (said == real || strings.HasPrefix(real, said+"."))
}

// inspect starts the image once, without a network, and asks each program for its version.
func inspect(t *testing.T, reference string) facts {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	run := func(args ...string) string {
		t.Helper()
		var stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, "docker", args...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("docker %s %s: %v\n%s", args[0], reference, err, stderr.String())
		}
		return string(out)
	}
	real := facts{versions: map[string]string{}}
	real.processor, real.user, _ = strings.Cut(strings.TrimSpace(run("image", "inspect", "--format", "{{.Architecture}} {{.Config.User}}", reference)), " ")

	commands := []string{"node", "bash", "git", "docker", "rg", "fd", "tini"}
	for _, agent := range workers.Agents {
		commands = append(commands, agent.Command)
	}
	// /work is the only folder that a job can write to, and the sandbox image keeps its home and /tmp there.
	script := `mkdir -p /work/home /work/tmp; . /etc/os-release; echo "system=$NAME"; echo "release=$VERSION_ID"
` + versionScript
	args := []string{"run", "--rm", "--network=none", "--tmpfs=/work:mode=1777,exec", "--env=HOME=/work/home", "--entrypoint=sh", reference, "-c", script, "sh"}
	for _, line := range strings.Split(run(append(args, commands...)...), "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "":
		case "system":
			real.system = value
		case "release":
			real.systemVersion = value
		default:
			real.versions[key] = parseVersion(value)
		}
	}
	return real
}

// versionScript prints name=status:output for each program that exists. Warnings go to another stream and are left out.
const versionScript = `for name; do
command -v "$name" >/dev/null || continue
output=$("$name" --version 2>/dev/null); status=$?
echo "$name=$status:$(echo "$output" | tr '\n' ' ')"
done`

// versionNumber is the first version in what a tool of an image printed. A number in the middle of a word is none.
var versionNumber = regexp.MustCompile(`(?:^|[\s(/@])v?(\d{1,6}(?:\.\d{1,6}){1,3})(?:$|[^\w.])`)

// parseVersion reads a version only from a program that ended well.
func parseVersion(value string) string {
	status, output, _ := strings.Cut(value, ":")
	if status != "0" {
		return "broken (--version ended with status " + status + ")"
	}
	if found := versionNumber.FindStringSubmatch(output); found != nil {
		return found[1]
	}
	return fmt.Sprintf("without a version (--version printed %q)", strings.TrimSpace(output))
}

const (
	tableStart = "<!-- The table comes from the worker.json files. Change those, then run make workers-table. -->\n"
	tableEnd   = "<!-- End of the table. -->\n"
)

func withTable(page, table string) (string, error) {
	before, rest, ok := strings.Cut(page, tableStart)
	_, after, closed := strings.Cut(rest, tableEnd)
	if !ok || !closed {
		return "", fmt.Errorf("workers/README.md has lost one of the lines around its table: %q and %q", tableStart, tableEnd)
	}
	return before + tableStart + "\n" + table + "\n" + tableEnd + after, nil
}

func table(list []description) string {
	var out strings.Builder
	out.WriteString("| Worker | Who it is for | System | Processor types | A sandbox for each job? | Agents | Tools |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	for i, worker := range list {
		system := strings.TrimSpace(worker.System.Name+" "+worker.System.Version) + ", " + worker.System.Where
		answer := map[string]string{"yes": "**Yes.**", "no": "**No.**", "optional": "**Only if you turn it on.**"}[worker.Sandbox.EachJob]
		programs, tools := "Your own", "Your own. The Nix setup adds "+strings.Join(worker.Tools, " and ")
		if worker.Packages != "own" {
			programs, tools = versions(worker.Agents), ""
			for _, image := range worker.Images {
				if image.RunsAgents {
					tools = versions(image.Tools)
				}
			}
		}
		fmt.Fprintf(&out, "| [%s](%s/README.md) | %s | %s | %s | %s %s | %s | %s |\n", worker.Name, folders[i], worker.For, system, processorWords(worker), answer, worker.Sandbox.Words, programs, tools)
	}
	return out.String()
}

func versions(programs map[string]string) string {
	var list []string
	for _, name := range slices.Sorted(maps.Keys(programs)) {
		list = append(list, name+" "+programs[name])
	}
	return strings.Join(list, ", ")
}

func processorWords(worker description) string {
	names := map[string]string{"amd64": "Intel and AMD (amd64)", "arm64": "ARM (arm64)"}
	if worker.System.Name == "macOS" {
		names["arm64"] = "Apple silicon (arm64)"
	}
	var list []string
	for _, processor := range worker.Processors {
		list = append(list, names[processor])
	}
	return strings.Join(list, ", ")
}

// pageProblems finds facts of the description that the Worker's own page does not give, and too many steps.
func pageProblems(worker description, page string) []string {
	var problems []string
	need := func(words string) {
		if !strings.Contains(page, words) {
			problems = append(problems, fmt.Sprintf("does not say %q", words))
		}
	}
	for name, version := range worker.Agents {
		need("| " + name + " | " + version + " |")
	}
	// The complete words: "git 2.56" is not in "git 2.560" or "git 2.56.1".
	says := func(text, words string) bool {
		return regexp.MustCompile(`(?m)(^|\s)` + regexp.QuoteMeta(words) + `([,.]?\s|[,.]?$)`).MatchString(text)
	}
	for _, image := range worker.Images {
		// The first line that names an image is the one that says what is in it.
		_, rest, found := strings.Cut(page, "`"+image.Name+"`")
		line, _, _ := strings.Cut(rest, "\n")
		if !found {
			need("`" + image.Name + "`")
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(image.Tools)) {
			if words := name + " " + image.Tools[name]; !says(line, words) {
				problems = append(problems, fmt.Sprintf("does not say %q in the line about %s", words, image.Name))
			}
		}
	}
	if words := worker.System.Name + " " + worker.System.Version; worker.System.Version != "" && !says(page, words) {
		problems = append(problems, fmt.Sprintf("does not say %q", words))
	}
	if worker.Packages == "own" {
		need("your own packages")
	}
	need("## What an agent can reach")
	_, steps, _ := strings.Cut(page, "## Set it up")
	if count := len(regexp.MustCompile(`(?m)^\d+\. `).FindAllString(steps, -1)); count < 1 || count > 5 {
		problems = append(problems, fmt.Sprintf("has %d steps under \"Set it up\", and must have one to five", count))
	}
	return problems
}

func load(t *testing.T) []description {
	t.Helper()
	list := make([]description, len(folders))
	for i, folder := range folders {
		var err error
		if list[i], err = workers.Load(folder); err != nil {
			t.Fatal(err)
		}
	}
	return list
}

func read(t *testing.T, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{root}, path...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func between(text, start, end string) string {
	_, rest, _ := strings.Cut(text, start)
	inside, _, _ := strings.Cut(rest, end)
	return inside
}

func quoted(text, before string) string {
	return between(text, before+`"`, `"`)
}
