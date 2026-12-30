package restapi

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	restprovider "github.com/leehosanganson/factory/internal/provider"
)

const (
	githubRequestTimeout       = 10 * time.Second
	maxGitHubResponseBytes     = 1 << 20
	maxGitHubFileBytes         = 64 << 10
	maxGitHubProjects          = 50
	githubTokenAdditionalData  = "github"
	githubUnreachableMessage   = "Factory could not reach GitHub. Try again."
	githubUnexpectedMessage    = "GitHub did not finish the check. Try again."
	githubRejectedTokenMessage = "GitHub did not accept that token."
	githubNotFoundMessage      = "That repository was not found, or this token cannot see it. Check the name, and that the token includes this repository."
	githubNoPushMessage        = "This token can read the repository but not change it. Give it Contents and Pull requests: Read and write."
)

var (
	githubRepositoryPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)
	githubAliasPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}$`)
	githubBranchPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,127}$`)
)

// githubFailure is a refusal that the browser can show as plain English.
type githubFailure struct {
	status  int
	code    string
	message string
}

func (f githubFailure) Error() string { return f.message }

// GitHubProject is a repository the operator connected for new work.
type GitHubProject struct {
	Alias      string    `json:"alias"`
	Repository string    `json:"repository"`
	BaseBranch string    `json:"base_branch"`
	AddedAt    time.Time `json:"added_at"`
}

type gitHubProjectsFile struct {
	Version  int             `json:"version"`
	Projects []GitHubProject `json:"projects"`
}

type gitHubTokenPayload struct {
	Token       string    `json:"token"`
	Login       string    `json:"login"`
	CommitName  string    `json:"commit_name"`
	CommitEmail string    `json:"commit_email"`
	SavedAt     time.Time `json:"saved_at"`
}

// gitHubIdentity is the commit author for a connected project. It comes from
// the GitHub account that saved the token, so commits belong to that person.
type gitHubIdentity struct {
	Name  string
	Email string
}

type sealedGitHubToken struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
	Sealed  []byte `json:"sealed"`
}

// githubConnect holds the operator's GitHub token and connected projects. The
// token is sealed on disk with AES-256-GCM and never leaves this process except
// as an Authorization header to GitHub.
type githubConnect struct {
	mu           sync.RWMutex
	aead         cipher.AEAD
	tokenPath    string
	projectsPath string
	static       map[string]struct{}
	reviewer     *restprovider.GitHubPublisher
	token        string
	login        string
	identity     gitHubIdentity
	savedAt      time.Time
	projects     []GitHubProject
	reserved     map[string]string // short names still used by imported tickets
	apiBase      string
	client       *http.Client
}

func newGitHubConnect(tokenPath, projectsPath string, secret [32]byte, static map[string]struct{}) (*githubConnect, error) {
	block, err := aes.NewCipher(secret[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	g := &githubConnect{
		aead:         aead,
		tokenPath:    tokenPath,
		projectsPath: projectsPath,
		static:       static,
		apiBase:      restprovider.GitHubAPIOrigin,
		client: &http.Client{Timeout: githubRequestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}
	if err := g.loadToken(); err != nil {
		return nil, err
	}
	if err := g.loadProjects(); err != nil {
		return nil, err
	}
	return g, nil
}

func (g *githubConnect) loadToken() error {
	data, err := os.ReadFile(g.tokenPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("GitHub connection unavailable")
	}
	var file sealedGitHubToken
	if len(data) > maxGitHubFileBytes || json.Unmarshal(data, &file) != nil || file.Version != 1 || len(file.Nonce) != g.aead.NonceSize() {
		return errors.New("invalid GitHub token file")
	}
	plain, err := g.aead.Open(nil, file.Nonce, file.Sealed, []byte(githubTokenAdditionalData))
	if err != nil {
		return errors.New("GitHub token cannot be opened with this model key secret")
	}
	var payload gitHubTokenPayload
	if json.Unmarshal(plain, &payload) != nil || !validModelKey(payload.Token) || payload.Login == "" {
		return errors.New("invalid GitHub token file")
	}
	identity := gitHubIdentity{Name: payload.CommitName, Email: payload.CommitEmail}
	if !validGitHubIdentity(identity) {
		// A token saved before commit identity existed stays unusable until the operator saves it again.
		return nil
	}
	g.token, g.login, g.identity, g.savedAt = payload.Token, payload.Login, identity, payload.SavedAt
	return nil
}

func (g *githubConnect) saveTokenLocked(token, login string, identity gitHubIdentity, savedAt time.Time) error {
	nonce := make([]byte, g.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	plain, err := json.Marshal(gitHubTokenPayload{Token: token, Login: login, CommitName: identity.Name, CommitEmail: identity.Email, SavedAt: savedAt})
	if err != nil {
		return err
	}
	data, err := json.Marshal(sealedGitHubToken{Version: 1, Nonce: nonce, Sealed: g.aead.Seal(nil, nonce, plain, []byte(githubTokenAdditionalData))})
	if err != nil {
		return err
	}
	if err := writePrivateFile(g.tokenPath, data); err != nil {
		return err
	}
	g.reviewer = nil
	g.token, g.login, g.identity, g.savedAt = token, login, identity, savedAt
	return nil
}

// forgetToken removes the sealed token. Connected projects stay in the
// registry, but they are unusable until a token is saved again.
func (g *githubConnect) forgetToken() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := os.Remove(g.tokenPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	g.reviewer = nil
	g.token, g.login, g.identity, g.savedAt = "", "", gitHubIdentity{}, time.Time{}
	return nil
}

func (g *githubConnect) loadProjects() error {
	if g.projectsPath == "" {
		return nil
	}
	data, err := os.ReadFile(g.projectsPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return errors.New("GitHub projects unavailable")
	}
	var file gitHubProjectsFile
	if len(data) > maxGitHubFileBytes || json.Unmarshal(data, &file) != nil || file.Version != 1 || len(file.Projects) > maxGitHubProjects {
		return errors.New("invalid GitHub projects file")
	}
	aliases := map[string]struct{}{}
	repositories := map[string]struct{}{}
	for _, project := range file.Projects {
		if !githubAliasPattern.MatchString(project.Alias) || project.Alias == "local" || g.aliasTaken(project.Alias, aliases) {
			return errors.New("invalid GitHub projects file: alias " + project.Alias + " is not usable")
		}
		if repository, ok := normalizeGitHubRepository(project.Repository); !ok || repository != project.Repository || !validGitHubBranch(project.BaseBranch) {
			return errors.New("invalid GitHub projects file: project " + project.Alias + " is not usable")
		}
		if _, seen := repositories[strings.ToLower(project.Repository)]; seen {
			return errors.New("invalid GitHub projects file: repository " + project.Repository + " is listed twice")
		}
		aliases[project.Alias] = struct{}{}
		repositories[strings.ToLower(project.Repository)] = struct{}{}
	}
	g.projects = file.Projects
	return nil
}

func (g *githubConnect) saveProjectsLocked() error {
	projects := g.projects
	if projects == nil {
		projects = []GitHubProject{}
	}
	data, err := json.Marshal(gitHubProjectsFile{Version: 1, Projects: projects})
	if err != nil {
		return err
	}
	return writePrivateFile(g.projectsPath, data)
}

// aliasTaken reports whether an alias is a configured repository, the reserved
// local alias, or an existing project. extra holds names already reserved in a
// batch, such as during load.
func (g *githubConnect) aliasTaken(alias string, extra map[string]struct{}) bool {
	if alias == "local" {
		return true
	}
	if _, ok := g.static[alias]; ok {
		return true
	}
	if _, ok := extra[alias]; ok {
		return true
	}
	for _, project := range g.projects {
		if project.Alias == alias {
			return true
		}
	}
	return false
}

// uniqueAliasLocked derives a free alias from a repository name, adding -2, -3,
// and so on when the base name is taken. taken lists names held by other
// project kinds, which a GitHub alias must avoid too.
func (g *githubConnect) uniqueAliasLocked(repositoryName string, taken map[string]struct{}) string {
	base := deriveGitHubAlias(repositoryName)
	candidate := base
	for n := 2; g.aliasTaken(candidate, taken); n++ {
		suffix := fmt.Sprintf("-%d", n)
		trimmed := base
		if limit := 39 - len(suffix); len(trimmed) > limit {
			trimmed = strings.TrimRight(trimmed[:limit], "-")
		}
		candidate = trimmed + suffix
	}
	return candidate
}

// deriveGitHubAlias maps a repository name to a bounded lowercase alias.
func deriveGitHubAlias(name string) string {
	var builder strings.Builder
	for _, char := range strings.ToLower(name) {
		if char >= 'a' && char <= 'z' || char >= '0' && char <= '9' || char == '-' {
			builder.WriteRune(char)
		} else {
			builder.WriteByte('-')
		}
	}
	alias := strings.Trim(builder.String(), "-")
	if len(alias) > 39 {
		alias = strings.TrimRight(alias[:39], "-")
	}
	if alias == "" {
		alias = "project"
	}
	return alias
}

// closeName runs before the project is there, and an error from it adds nothing.
func (g *githubConnect) addProject(token, repository, baseBranch string, now time.Time, taken map[string]struct{}, closeName func(alias string) error) (GitHubProject, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.token == "" || g.token != token {
		return GitHubProject{}, githubFailure{status: http.StatusConflict, code: "github_not_connected", message: "Connect GitHub before adding a repository."}
	}
	for _, project := range g.projects {
		if strings.EqualFold(project.Repository, repository) {
			return GitHubProject{}, githubFailure{status: http.StatusConflict, code: "project_exists", message: "That repository is already connected as " + project.Alias + "."}
		}
	}
	if len(g.projects) >= maxGitHubProjects {
		return GitHubProject{}, githubFailure{status: http.StatusConflict, code: "project_limit", message: fmt.Sprintf("Factory can connect up to %d repositories.", maxGitHubProjects)}
	}
	_, name, _ := strings.Cut(repository, "/")
	alias := ""
	for held, source := range g.reserved {
		if strings.EqualFold(source, repository) {
			if g.aliasTaken(held, nil) {
				return GitHubProject{}, githubFailure{status: http.StatusConflict, code: "project_exists", message: "That project name is already in use."}
			}
			alias = held
			break
		}
	}
	if alias == "" {
		alias = g.uniqueAliasLocked(name, taken)
	}
	project := GitHubProject{Alias: alias, Repository: repository, BaseBranch: baseBranch, AddedAt: now}
	if err := closeName(project.Alias); err != nil {
		return GitHubProject{}, err
	}
	g.projects = append(g.projects, project)
	if err := g.saveProjectsLocked(); err != nil {
		g.projects = g.projects[:len(g.projects)-1]
		return GitHubProject{}, err
	}
	return project, nil
}

func (g *githubConnect) removeProject(alias string) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for i, project := range g.projects {
		if project.Alias != alias {
			continue
		}
		previous := g.projects
		g.projects = append(append([]GitHubProject{}, g.projects[:i]...), g.projects[i+1:]...)
		if err := g.saveProjectsLocked(); err != nil {
			g.projects = previous
			return false, err
		}
		return true, nil
	}
	return false, nil
}

// Scope the review cache to the current credential. Do not hold the lock during HTTP requests.
func (g *githubConnect) projectReviewer(alias, repository string) *restprovider.GitHubPublisher {
	g.mu.Lock()
	defer g.mu.Unlock()
	project, token, ok := g.projectLocked(alias)
	if !ok || !strings.EqualFold(project.Repository, repository) {
		return nil
	}
	if g.reviewer == nil {
		g.reviewer = restprovider.NewGitHubPublisherWithTokenPushAt(g.apiBase, token, g.client, nil)
	}
	return g.reviewer
}

// project returns a connected project and the token that serves it. A project
// is usable only while a token is connected.
func (g *githubConnect) project(alias string) (GitHubProject, string, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.projectLocked(alias)
}

// projectLocked is project for a caller that already holds lockForClaim.
func (g *githubConnect) projectLocked(alias string) (GitHubProject, string, bool) {
	if g == nil || g.token == "" {
		return GitHubProject{}, "", false
	}
	for _, project := range g.projects {
		if project.Alias == alias {
			return project, g.token, true
		}
	}
	return GitHubProject{}, "", false
}

// lockForClaim read-locks the connection for one Worker claim, so the project
// aliases offered to the claim and the token handed out with the job come from
// the same connected state. A nil connection has no projects.
func (g *githubConnect) lockForClaim() func() {
	if g == nil {
		return func() {}
	}
	g.mu.RLock()
	return g.mu.RUnlock
}

// projectAliasesLocked lists connected project aliases while a token is
// connected. The caller holds lockForClaim.
func (g *githubConnect) projectAliasesLocked() []string {
	if g == nil || g.token == "" {
		return nil
	}
	aliases := make([]string, 0, len(g.projects))
	for _, project := range g.projects {
		aliases = append(aliases, project.Alias)
	}
	return aliases
}

// usableProjects lists the projects a submitter may choose, or none while
// GitHub is disconnected.
func (g *githubConnect) usableProjects() []GitHubProject {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.token == "" {
		return nil
	}
	return append([]GitHubProject{}, g.projects...)
}

func (g *githubConnect) snapshot() (connected bool, login, lastFour string, projects []GitHubProject) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	projects = append([]GitHubProject{}, g.projects...)
	if len(g.token) >= 4 {
		lastFour = g.token[len(g.token)-4:]
	}
	return g.token != "", g.login, lastFour, projects
}

func writePrivateFile(path string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// normalizeGitHubRepository accepts owner/repo, a github.com URL to it, or either
// with a trailing .git, and returns owner/repo.
func normalizeGitHubRepository(input string) (string, bool) {
	value := strings.TrimSpace(input)
	value = strings.TrimPrefix(value, "https://github.com/")
	value = strings.TrimSuffix(value, "/")
	value = strings.TrimSuffix(value, ".git")
	if !githubRepositoryPattern.MatchString(value) || strings.Contains(value, "..") {
		return "", false
	}
	_, name, _ := strings.Cut(value, "/")
	if strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".git") {
		return "", false
	}
	return value, true
}

func validGitHubBranch(name string) bool {
	return githubBranchPattern.MatchString(name) && !strings.Contains(name, "..") && !strings.Contains(name, "//") && !strings.HasSuffix(name, "/")
}

// githubGET fetches one GitHub API document. A non-200 status is returned for the
// caller to map to plain English; it is not an error here.
func (g *githubConnect) githubGET(ctx context.Context, token, endpoint string, target any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, githubRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return 0, githubFailure{status: http.StatusBadGateway, code: "github_unreachable", message: githubUnreachableMessage}
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := g.client.Do(req)
	if err != nil {
		return 0, githubFailure{status: http.StatusBadGateway, code: "github_unreachable", message: githubUnreachableMessage}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return resp.StatusCode, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxGitHubResponseBytes+1))
	if err != nil || len(data) > maxGitHubResponseBytes || json.Unmarshal(data, target) != nil {
		return 0, githubFailure{status: http.StatusBadGateway, code: "github_unexpected", message: githubUnexpectedMessage}
	}
	return http.StatusOK, nil
}

type gitHubAccount struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	Name  string `json:"name"`
}

// fetchAccount checks a token with GitHub and returns the account login and the
// commit identity that a project connected with this token will use.
func (g *githubConnect) fetchAccount(ctx context.Context, token string) (string, gitHubIdentity, error) {
	var user gitHubAccount
	status, err := g.githubGET(ctx, token, g.apiBase+"/user", &user)
	if err != nil {
		return "", gitHubIdentity{}, err
	}
	switch {
	case status == http.StatusOK && validGitHubLogin(user.Login) && user.ID > 0:
		return user.Login, identityForAccount(user), nil
	case status == http.StatusUnauthorized:
		return "", gitHubIdentity{}, githubFailure{status: http.StatusUnprocessableEntity, code: "github_token_rejected", message: githubRejectedTokenMessage}
	default:
		return "", gitHubIdentity{}, githubFailure{status: http.StatusBadGateway, code: "github_unexpected", message: githubUnexpectedMessage}
	}
}

// identityForAccount uses the display name when it is safe on a commit author
// line and the login otherwise. The email is the account's GitHub noreply
// address, which GitHub links back to the account.
func identityForAccount(user gitHubAccount) gitHubIdentity {
	name := strings.TrimSpace(user.Name)
	if !validCommitIdentityName(name) {
		name = user.Login
	}
	return gitHubIdentity{Name: name, Email: fmt.Sprintf("%d+%s@users.noreply.github.com", user.ID, user.Login)}
}

const (
	maxCommitNameBytes  = 100
	maxCommitEmailBytes = 254
)

func validCommitIdentityName(name string) bool {
	return name != "" && len(name) <= maxCommitNameBytes && !strings.ContainsAny(name, "<>\x00\r\n")
}

func validGitHubIdentity(identity gitHubIdentity) bool {
	return validCommitIdentityName(identity.Name) && identity.Email != "" && len(identity.Email) <= maxCommitEmailBytes && !strings.ContainsAny(identity.Email, "<> \x00\r\n")
}

// identityLocked returns the commit identity for connected projects. The caller
// holds lockForClaim.
func (g *githubConnect) identityLocked() gitHubIdentity {
	return g.identity
}

type githubRepositoryResponse struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Permissions   *struct {
		Push bool `json:"push"`
	} `json:"permissions"`
}

// checkRepository confirms the token can read and push a repository and returns
// its canonical name and default branch.
func (g *githubConnect) checkRepository(ctx context.Context, token, repository string) (githubRepositoryResponse, error) {
	var repo githubRepositoryResponse
	status, err := g.githubGET(ctx, token, g.apiBase+"/repos/"+repository, &repo)
	if err != nil {
		return repo, err
	}
	switch status {
	case http.StatusOK:
	case http.StatusUnauthorized:
		return repo, githubFailure{status: http.StatusUnprocessableEntity, code: "github_token_rejected", message: githubRejectedTokenMessage}
	case http.StatusNotFound, http.StatusMovedPermanently, http.StatusFound, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return repo, githubFailure{status: http.StatusUnprocessableEntity, code: "github_repository_not_found", message: githubNotFoundMessage}
	default:
		return repo, githubFailure{status: http.StatusBadGateway, code: "github_unexpected", message: githubUnexpectedMessage}
	}
	if repo.Permissions == nil || !repo.Permissions.Push {
		return repo, githubFailure{status: http.StatusUnprocessableEntity, code: "github_repository_not_writable", message: githubNoPushMessage}
	}
	if !validGitHubBranch(repo.DefaultBranch) {
		return repo, githubFailure{status: http.StatusUnprocessableEntity, code: "github_default_branch_unusable", message: "That repository's default branch name is not one Factory can use."}
	}
	if repo.FullName == "" {
		repo.FullName = repository
	}
	if !githubRepositoryPattern.MatchString(repo.FullName) || !strings.EqualFold(repo.FullName, repository) {
		return repo, githubFailure{status: http.StatusBadGateway, code: "github_unexpected", message: githubUnexpectedMessage}
	}
	return repo, nil
}

func validGitHubLogin(login string) bool {
	return login != "" && len(login) <= 39 && !strings.ContainsAny(login, " /\\?#")
}

// currentToken returns the connected token, if any, for a GitHub call.
func (g *githubConnect) currentToken() (string, bool) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.token, g.token != ""
}
