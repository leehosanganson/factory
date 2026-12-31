package runtime

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/leehosanganson/factory/internal/checkoutput"
	"github.com/leehosanganson/factory/internal/hostsandbox"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	restserver "github.com/leehosanganson/factory/internal/server"
	restworker "github.com/leehosanganson/factory/internal/worker"
	restworkflow "github.com/leehosanganson/factory/internal/workflow"
)

// remoteCheckTimeout bounds one check. It is a variable so tests can shorten it.
var remoteCheckTimeout = 15 * time.Minute

// remoteCheckBudgetPercent bounds all checks together as a share of the job
// time remaining when the checks start.
const remoteCheckBudgetPercent = 40

// remoteCheck is one command the Worker runs after the harness succeeds.
// Advisory checks never fail the job; configured checks do.
type remoteCheck struct {
	Name     string
	Argv     []string
	Advisory bool
	// Website marks the built-in website check, which runs no program. Pages and
	// PagesCapped record the HTML files it reads, listed when the plan was made.
	Website     bool
	Pages       []string
	PagesCapped bool
}

// remoteCheckPlan lists the checks to run. When it has none, limitation
// explains why, so the evidence never reports a missing check as a pass.
type remoteCheckPlan struct {
	checks     []remoteCheck
	since      string // baseline for the unabridged list passed to checks
	limitation string
	// redact hides the run's secrets in what the checks print.
	redact func(string) string
}

func configuredCheckPlan(checks [][]string) remoteCheckPlan {
	plan := remoteCheckPlan{}
	for i, argv := range checks {
		plan.checks = append(plan.checks, remoteCheck{Name: fmt.Sprintf("check-%02d", i+1), Argv: argv})
	}
	if len(checks) == 0 {
		plan.limitation = restjobs.LimitationNoChecksConfigured
	}
	return plan
}

// planRemoteChecks chooses operator-configured checks first. Otherwise the
// project's chosen preset decides; automatic (or a missing or unknown preset)
// uses advisory project checks detected in worktree, unless auto_checks is disabled.
// Automatic falls back to the website check only when no project checks are
// detected and the worktree has HTML pages; detected checks never run with it.
func planRemoteChecks(config restserver.RemoteWorkerConfig, worktree, preset string) remoteCheckPlan {
	if len(config.VerificationChecks) > 0 {
		return configuredCheckPlan(config.VerificationChecks)
	}
	switch preset {
	case restjobs.ProjectChecksNone:
		return remoteCheckPlan{limitation: restjobs.LimitationChecksChosenNone}
	case restjobs.ProjectChecksWebsite:
		return websiteCheckPlan(worktree)
	}
	if !config.AutoChecksEnabled() {
		return configuredCheckPlan(nil)
	}
	plan := remoteCheckPlan{limitation: restjobs.LimitationNoProjectChecksFound}
	for _, detected := range detectChecks(worktree) {
		plan.checks = append(plan.checks, remoteCheck{Name: detected.ID, Argv: detected.Argv, Advisory: true})
	}
	if len(plan.checks) > 0 {
		return remoteCheckPlan{checks: plan.checks}
	}
	if website := websiteCheckPlan(worktree); len(website.checks) > 0 {
		return website
	}
	return plan
}

func maySkipChecks(config restserver.RemoteWorkerConfig, preset string) bool {
	return len(config.VerificationChecks) == 0 && preset != restjobs.ProjectChecksNone && (preset == restjobs.ProjectChecksWebsite || config.AutoChecksEnabled())
}

func (p *remoteCheckPlan) skipIfUnchanged(ctx context.Context, worktree, start string) bool {
	if restworker.CleanProjectCommit(ctx, worktree, start) == "" {
		return false
	}
	*p = remoteCheckPlan{limitation: restjobs.LimitationNoProjectFilesChanged}
	return true
}

// projectChecks plans and runs a FactoryExecutor job's checks the way a Worker
// with a native agent does: the project's saved choice, then checks detected in
// the job worktree unless autoChecks is off. The executor runs operator
// verification_checks itself and calls this only when there are none.
func projectChecks(autoChecks bool, preset func(alias string) (string, error), cacheRoot string, redact func(string) string) restworker.ProjectChecker {
	return func(ctx context.Context, job restjobs.Snapshot, worktree, sourceCommit string) (restworker.ProjectCheckResult, error) {
		chosen, err := preset(job.Request.Repository)
		if err != nil {
			return restworker.ProjectCheckResult{Evidence: configuredCheckPlan(nil).evidence()}, err
		}
		config := restserver.RemoteWorkerConfig{AutoChecks: &autoChecks}
		var plan remoteCheckPlan
		if !maySkipChecks(config, chosen) || !plan.skipIfUnchanged(ctx, worktree, sourceCommit) {
			plan = planRemoteChecks(config, worktree, chosen)
		}
		plan.redact = redact
		evidence, err := runRemoteCheckPlan(ctx, worktree, plan, cacheRoot)
		names := make([]string, len(plan.checks))
		for i, check := range plan.checks {
			names[i] = pullRequestCheckName(check)
		}
		return restworker.ProjectCheckResult{Evidence: evidence, Names: names, NoChecksReason: noChecksReason(plan.limitation)}, err
	}
}

// savedProjectChecks reads a project's saved check choice from store. A store
// that keeps no choices gives automatic, the default.
func savedProjectChecks(store any) func(string) (string, error) {
	return func(alias string) (string, error) {
		if presets, ok := store.(restjobs.ProjectCheckPresetStore); ok {
			return presets.ProjectCheckPreset(alias)
		}
		return restjobs.ProjectChecksAutomatic, nil
	}
}

// websiteCheckPlan plans the built-in website check when the worktree has HTML pages.
func websiteCheckPlan(worktree string) remoteCheckPlan {
	pages := listWebsitePages(worktree)
	if len(pages.pages) == 0 {
		return remoteCheckPlan{limitation: restjobs.LimitationNoWebPagesFound}
	}
	return remoteCheckPlan{checks: []remoteCheck{{Name: restjobs.VerificationCheckWebsite, Website: true, Pages: pages.pages, PagesCapped: pages.capped}}}
}

// pullRequestCheckName names a planned check in the pull request. A command
// check shows its command; the website check runs no command, so it gets a plain name.
func pullRequestCheckName(check remoteCheck) string {
	if check.Website {
		return websiteCheckName(len(check.Pages), check.PagesCapped)
	}
	return strings.Join(check.Argv, " ")
}

func websiteCheckName(pages int, capped bool) string {
	if capped {
		return fmt.Sprintf("Website pages and links (%d+ pages)", pages)
	}
	if pages == 1 {
		return "Website pages and links (1 page)"
	}
	return fmt.Sprintf("Website pages and links (%d pages)", pages)
}

// noChecksReason is the plain sentence the pull request gives when no checks
// ran. It returns "" when no check is set up, so the pull request says so.
func noChecksReason(limitation string) string {
	switch limitation {
	case restjobs.LimitationChecksChosenNone:
		return "The project owner chose to check this change themselves."
	case restjobs.LimitationNoWebPagesFound:
		return "Factory found no web pages (.html files) to check."
	case restjobs.LimitationNotebookChecksSkipped:
		return "Factory did not run checks because this is a notebook."
	}
	return ""
}

func (p remoteCheckPlan) evidence() restjobs.VerificationEvidence {
	evidence := restjobs.VerificationEvidence{Checks: make([]restjobs.VerificationCheck, len(p.checks)), Limitations: []string{restjobs.LimitationAgentNotVerdict}}
	if p.limitation != "" {
		evidence.Limitations = append(evidence.Limitations, p.limitation)
	}
	for i, check := range p.checks {
		evidence.Checks[i] = restjobs.VerificationCheck{Name: check.Name, Outcome: restjobs.VerificationNotCompleted}
		if !check.Advisory && !check.Website {
			evidence.Checks[i].Description = checkDescription(check.Argv)
		}
	}
	return evidence
}

// checkDescription says what an operator-configured check ran, in the form
// the request page shows it. Control characters are replaced and the text is
// cut to the evidence bound on a whole character.
func checkDescription(argv []string) string {
	text := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.Join(argv, " "))
	if len(text) <= restjobs.MaxVerificationDescriptionBytes {
		return text
	}
	cut := restjobs.MaxVerificationDescriptionBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

func remoteCheckEvidence(checks [][]string) restjobs.VerificationEvidence {
	return configuredCheckPlan(checks).evidence()
}

// errCheckNotPassed is a required check that ran and did not pass, as opposed to
// a check that could not be started.
var errCheckNotPassed = errors.New("configured Worker check did not pass")

func runRemoteChecks(ctx context.Context, workdir string, checks [][]string) (restjobs.VerificationEvidence, error) {
	return runRemoteCheckPlan(ctx, workdir, configuredCheckPlan(checks), "")
}

// runRemoteCheckPlan runs plan in workdir. cacheRoot holds the persistent,
// Worker-owned tool caches for advisory checks; it must lie outside workdir.
func runRemoteCheckPlan(ctx context.Context, workdir string, plan remoteCheckPlan, cacheRoot string) (restjobs.VerificationEvidence, error) {
	return runRemoteCheckPlanIn(ctx, nil, workdir, plan, cacheRoot)
}

// runRemoteCheckPlanIn is runRemoteCheckPlan with the checks confined by host when it is set. Each check's
// writable folders are its own scratch folder and, for advisory checks, the tool caches.
func runRemoteCheckPlanIn(ctx context.Context, host *hostsandbox.Sandbox, workdir string, plan remoteCheckPlan, cacheRoot string) (restjobs.VerificationEvidence, error) {
	evidence := plan.evidence()
	if len(plan.checks) == 0 {
		return evidence, nil
	}
	var printed checkoutput.Recorder
	if plan.checks[0].Website {
		// The website check reads files only, so it skips the advisory process setup.
		printed.Start()
		evidence.Checks[0] = runWebsiteCheck(ctx, workdir, plan.checks[0])
		printed.Record(&evidence.Checks[0], nil)
		if evidence.Checks[0].Outcome == restjobs.VerificationCanceled {
			return evidence, ctx.Err()
		}
		return evidence, nil
	}
	var env []string
	setupFailure := func(index int, err error) (restjobs.VerificationEvidence, error) {
		if errors.Is(err, syscall.ENOSPC) {
			evidence.Checks[index].Detail = checkDiskFull
		}
		if !plan.checks[index].Advisory {
			return evidence, errCheckNotPassed
		}
		return evidence, nil
	}
	var cache *checkCache
	if cacheRoot != "" {
		shared := cacheRoot
		if host != nil && filepath.Base(filepath.Dir(cacheRoot)) == "check-cache" {
			shared = filepath.Dir(cacheRoot)
		}
		if pathWithin(shared, workdir) {
			return evidence, nil
		}
		var err error
		cache, err = openCheckCache(shared)
		if err != nil {
			return setupFailure(0, err)
		}
		defer cache.finish(ctx)
		if err := cache.before(ctx); err != nil {
			return setupFailure(0, err)
		}
	}

	scratch, err := os.MkdirTemp("", "factory-checks-")
	if err != nil {
		return setupFailure(0, err)
	}
	defer os.RemoveAll(scratch)
	runner := restworkflow.ProcessPipelineCheckRunner{Sandbox: host, StateDir: scratch}
	if plan.checks[0].Advisory {
		caches, err := prepareCheckCaches(cacheRoot, workdir)
		if err != nil {
			return setupFailure(0, err)
		}
		before, err := snapshotWorktreePaths(workdir)
		if err != nil {
			return evidence, nil
		}
		// Advisory checks must not leave build outputs, coverage files, or
		// caches in the worktree, where they would reach the changes evidence,
		// the commit, or the download. Configured checks keep their effects.
		defer func() {
			if err := removeCreatedWorktreePaths(workdir, before); err != nil {
				// Only a generic line: leftovers may be in the worktree, but
				// file names and contents are not logged.
				log.Print("advisory check cleanup incomplete; leftover files may appear in the job changes")
			}
		}()
		env = advisoryCheckEnvironment(workdir, scratch, caches)
		runner.ReadWrite = []string{caches.xdg, caches.goBuild, caches.goModules, caches.npm}
	} else {
		env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + workdir, "PWD=" + workdir}
	}
	paths, readErr := checkChangedPaths(ctx, workdir, plan.since)
	budgetEnd := remoteCheckBudgetEnd(ctx, len(plan.checks))
	for i, check := range plan.checks {
		if len(check.Argv) == 0 {
			return evidence, errors.New("invalid configured check")
		}
		if i > 0 && cache != nil {
			if err := cache.before(ctx); err != nil {
				return setupFailure(i, err)
			}
		}
		printed = checkoutput.Recorder{}
		checkEnv, marker, cleanup := checkoutput.Environment(env, scratch, paths, readErr)
		outcome, detail, runErr := runRemoteCheck(ctx, runner, workdir, check.Argv, checkEnv, marker, budgetEnd, &printed)
		cleanup()
		evidence.Checks[i].Outcome, evidence.Checks[i].Detail = outcome, detail
		printed.Record(&evidence.Checks[i], plan.redact)
		if outcome == restjobs.VerificationFailed && diskFullOutput.MatchString(evidence.Checks[i].Output) {
			evidence.Checks[i].Outcome, evidence.Checks[i].Detail = restjobs.VerificationNotCompleted, checkDiskFull
		} else {
			diagnoseCheck(ctx, runner, workdir, check.Argv[0], checkEnv, errors.Is(runErr, exec.ErrNotFound), &evidence.Checks[i])
		}
		if outcome == restjobs.VerificationPassed || detail == restjobs.VerificationSkippedDetail {
			continue
		}
		if outcome == restjobs.VerificationCanceled {
			return evidence, ctx.Err()
		}
		if check.Advisory {
			continue
		}
		return evidence, errCheckNotPassed
	}
	return evidence, nil
}

func checkMergeBase(ctx context.Context, root, workdir, branch string) (string, error) {
	if branch != "" {
		return remoteChangesOutput(remoteChangesGit(ctx, workdir, nil, "merge-base", "refs/remotes/origin/"+branch, "HEAD"))
	}
	// Without a tracking branch, the project itself holds the applied ticket commits.
	shallow, err := remoteChangesOutput(remoteChangesGit(ctx, root, nil, "rev-parse", "--is-shallow-repository"))
	if err != nil || shallow == "true" {
		return "", errors.New("project history is unavailable")
	}
	tip, err := remoteChangesOutput(remoteChangesGit(ctx, workdir, nil, "rev-parse", "--verify", "HEAD^{commit}"))
	if err != nil {
		return "", err
	}
	return remoteChangesOutput(remoteChangesGit(ctx, root, nil, "merge-base", tip, "HEAD"))
}

// Use the same isolated index as downloads, not the capped evidence or the agent's index.
func checkChangedPaths(ctx context.Context, workdir, since string) ([]byte, error) {
	base, env, cleanup, err := remoteDownloadIndex(ctx, workdir)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	if since != "" {
		base, err = remoteChangesOutput(remoteChangesGit(ctx, workdir, nil, "rev-parse", "--verify", since+"^{commit}"))
		if err != nil {
			return nil, err
		}
	}
	return remoteChangesGit(ctx, workdir, env, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", base, "--").Output()
}

func checkTimeLimit() string {
	limit := remoteCheckTimeout.String()
	if remoteCheckTimeout%time.Minute == 0 {
		limit = fmt.Sprintf("%d minutes", remoteCheckTimeout/time.Minute)
	}
	return "Time ran out (" + limit + " per check)."
}

const checkBudgetLimit = "Time ran out (checks share 40% of the remaining run time)."

// runRemoteCheck runs one check under the per-check timeout and the remaining
// budget. The process group is killed on timeout or cancellation.
func runRemoteCheck(ctx context.Context, runner restworkflow.ProcessPipelineCheckRunner, workdir string, argv, env []string, marker string, budgetEnd time.Time, printed *checkoutput.Recorder) (string, string, error) {
	if ctx.Err() != nil {
		return restjobs.VerificationCanceled, "", nil
	}
	remaining := time.Until(budgetEnd)
	if remaining <= 0 {
		return restjobs.VerificationNotCompleted, checkBudgetLimit, nil
	}
	limit := min(remoteCheckTimeout, remaining)
	checkCtx, stop := context.WithTimeout(ctx, limit)
	defer stop()
	printed.Start()
	code, err := runner.Run(checkCtx, workdir, argv, printed, env)
	switch {
	case ctx.Err() != nil:
		return restjobs.VerificationCanceled, "", nil
	case checkCtx.Err() != nil:
		if remaining < remoteCheckTimeout {
			return restjobs.VerificationNotCompleted, checkBudgetLimit, nil
		}
		return restjobs.VerificationNotCompleted, checkTimeLimit(), nil
	case errors.Is(err, syscall.ENOSPC):
		return restjobs.VerificationNotCompleted, checkDiskFull, nil
	case err == nil && checkoutput.Skipped(code, marker):
		return restjobs.VerificationNotCompleted, restjobs.VerificationSkippedDetail, nil
	case err == nil:
		return restjobs.VerificationPassed, "", nil
	default:
		return restjobs.VerificationFailed, "", err
	}
}

func remoteCheckBudgetEnd(ctx context.Context, count int) time.Time {
	now := time.Now()
	if deadline, ok := ctx.Deadline(); ok {
		return now.Add(time.Until(deadline) * remoteCheckBudgetPercent / 100)
	}
	return now.Add(remoteCheckTimeout * time.Duration(count))
}

// checkCaches are persistent tool caches shared by advisory checks across jobs.
type checkCaches struct {
	goModules, goBuild, npm, xdg string
}

// prepareCheckCaches creates the shared cache directories under root, which
// must not be inside workdir so that cache writes never reach the snapshot.
func prepareCheckCaches(root, workdir string) (checkCaches, error) {
	if root == "" {
		return checkCaches{}, errors.New("check cache root is required")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil || pathWithin(absRoot, workdir) {
		return checkCaches{}, errors.New("check cache root must be outside the worktree")
	}
	caches := checkCaches{
		goModules: filepath.Join(absRoot, "go-mod"),
		goBuild:   filepath.Join(absRoot, "go-build"),
		npm:       filepath.Join(absRoot, "npm"),
		xdg:       filepath.Join(absRoot, "xdg"),
	}
	for _, dir := range []string{absRoot, caches.goModules, caches.goBuild, caches.npm, caches.xdg} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return checkCaches{}, err
		}
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return checkCaches{}, errors.New("unsafe check cache directory")
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return checkCaches{}, err
		}
	}
	return caches, nil
}

// pathWithin reports whether path is dir or lies beneath it.
func pathWithin(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// advisoryCheckEnvironment gives detected checks no inherited secrets. HOME
// and TMPDIR are per run and removed afterwards; tool caches are shared.
func advisoryCheckEnvironment(workdir, scratch string, caches checkCaches) []string {
	return []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + scratch,
		"PWD=" + workdir,
		"TMPDIR=" + scratch,
		"XDG_CACHE_HOME=" + caches.xdg,
		"GOCACHE=" + caches.goBuild,
		"GOMODCACHE=" + caches.goModules,
		"GOPATH=" + filepath.Join(scratch, "go"),
		"npm_config_cache=" + caches.npm,
	}
}

// snapshotWorktreePaths records every path under root except Git metadata.
func snapshotWorktreePaths(root string) (map[string]bool, error) {
	paths := make(map[string]bool)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		paths[rel] = true
		return nil
	})
	return paths, err
}

// removeCreatedWorktreePaths removes paths that are absent from before. Paths
// that existed before, including files the harness wrote, are left alone.
func removeCreatedWorktreePaths(root string, before map[string]bool) error {
	var created []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		if entry.Name() == ".git" {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if before[rel] {
			return nil
		}
		created = append(created, path)
		if entry.IsDir() {
			return filepath.SkipDir
		}
		return nil
	})
	for _, path := range created {
		if removeErr := os.RemoveAll(path); removeErr != nil && err == nil {
			err = removeErr
		}
	}
	return err
}
