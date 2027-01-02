package runtime

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/leehosanganson/factory/internal/api"
	restjobs "github.com/leehosanganson/factory/internal/jobs"
	"github.com/leehosanganson/factory/internal/provider"
	"github.com/leehosanganson/factory/internal/server"
	"github.com/leehosanganson/factory/internal/web"
	"github.com/leehosanganson/factory/internal/worker"
	"github.com/leehosanganson/factory/internal/workflow"
	"github.com/leehosanganson/factory/internal/workspace"
)

const (
	defaultShutdownTimeout = 15 * time.Second
	sweepInterval          = time.Hour
	sweepTimeout           = 30 * time.Second
	maxHeaderBytes         = 1 << 20
)

// runtimeOptions contains injectable seams for runtime lifecycle tests.
type runtimeOptions struct {
	Listen          func(string, string) (net.Listener, error)
	ListenWorker    func(string, string, *tls.Config) (net.Listener, error)
	OpenStore       func(restserver.Config) (restjobs.Store, error)
	Executor        restworker.Executor
	Publisher       restprovider.Publisher
	ResultsBase     string
	ShutdownTimeout time.Duration
	Log             *log.Logger
	WorkspaceGit    func(context.Context, string, ...string) error
	WorkspaceNow    func() time.Time
	SweepInterval   time.Duration
	SchedulePoll    time.Duration
	PhoneAlertPoll  time.Duration
	BootIDReader    io.Reader
}

type providerReconciliationStore interface {
	Get(string) (restjobs.Snapshot, error)
	ProviderAttempt(string) (restjobs.ProviderAttempt, error)
	ProviderObservation(string) (restjobs.ProviderObservation, error)
	ObserveProviderOutcome(string, restjobs.ProviderOutcome) error
	RecoveryNeeded(string) bool
}

type interruptedDispositionStore interface {
	ResolveInterrupted(string, restjobs.InterruptedDisposition) error
	RecoveryNeeded(string) bool
}

// Run starts the REST server and blocks until ctx is canceled or serving fails.
func closeLocalStore(store restjobs.Store) {
	if closer, ok := store.(interface{ CloseStore() error }); ok {
		_ = closer.CloseStore()
	} else {
		store.Close()
	}
}

func Run(ctx context.Context, config restserver.Config) error {
	return run(ctx, config, runtimeOptions{})
}

func run(ctx context.Context, config restserver.Config, options runtimeOptions) error {
	if config.WorkerController != nil {
		return errors.New("worker_controller is only valid in worker mode")
	}
	if ctx == nil {
		return errors.New("server context must not be nil")
	}
	if err := config.Validate(); err != nil {
		return fmt.Errorf("invalid REST server config: %w", err)
	}
	if err := config.ValidateServerAuth(); err != nil {
		return fmt.Errorf("invalid REST server config: %w", err)
	}
	principals, err := restserver.LoadPrincipalResolver(config)
	if err != nil {
		return err
	}
	if err := restweb.ValidatePublicMode(); err != nil {
		return err
	}
	if err := restweb.SetupAccountFromEnvironment(config.WebUI.SetupDirectory, config.WebUI.OperatorID); err != nil {
		return err
	}
	var passwords *restserver.PasswordAccounts
	if config.WebUI.PasswordFile != "" {
		passwords, err = restserver.LoadPasswordAccounts(config.WebUI.PasswordFile, config.Principals, config.WebUI.OperatorID)
		if err != nil {
			return err
		}
	}
	var accounts *restserver.AccountStore
	if config.WebUI.SetupDirectory != "" {
		accounts = restserver.OpenAccountStore(filepath.Join(config.WebUI.SetupDirectory, "web-passwords.json"), config.WebUI.OperatorID, config.Principals)
	}
	var modelKeysFile string
	var modelKeySecret restserver.ModelKeySecret
	if config.WebUI.ModelKeySecretFile != "" {
		if modelKeySecret, err = restserver.LoadModelKeySecret(config.WebUI.ModelKeySecretFile); err != nil {
			return err
		}
		modelKeysFile = filepath.Join(config.WebUI.SetupDirectory, "model-keys.json")
		// The same key, kept apart from the setup directory, seals two-step sign-in secrets.
		if secret, ok := modelKeySecret.Key(); ok && accounts != nil {
			if err := accounts.UseTwoStepKey(secret); err != nil {
				return err
			}
		}
	}
	signInProviders, signInNote, err := loadSignInProviders(config.WebUI.SignInProviders, config.WebUI.SetupDirectory)
	if err != nil {
		return err
	}
	key := principals.APIKey()
	workersEnabled := config.WorkersEnabledValue()
	var bootID string
	if workersEnabled {
		reader := options.BootIDReader
		if reader == nil {
			reader = rand.Reader
		}
		bootID, err = processBootIDWithReader(reader)
		if err != nil {
			return err
		}
	}
	openStore := options.OpenStore
	if openStore == nil {
		openStore = restworker.NewLocalServerJobManager
	}
	store, err := openStore(config)
	if err != nil {
		return err
	}
	workerID := config.WorkerID
	if workerID == "" {
		workerID = fmt.Sprintf("factory-%d", os.Getpid())
	}
	if workersEnabled {
		if identityStore, ok := store.(interface{ SetWorkerIdentity(string, string) error }); ok {
			if err := identityStore.SetWorkerIdentity(workerID, bootID); err != nil {
				closeLocalStore(store)
				return err
			}
		}
	}
	publisher := options.Publisher
	if publisher == nil && config.Provider.Backend != "" && workersEnabled {
		var err error
		publisher, err = newProviderPublisher(config.Provider)
		if err != nil {
			closeLocalStore(store)
			return err
		}
	}
	if publisher != nil && workersEnabled {
		probeCtx, cancelProbe := context.WithTimeout(ctx, 5*time.Second)
		probeErr := publisher.Ping(probeCtx)
		cancelProbe()
		if probeErr != nil {
			closeLocalStore(store)
			return providerUnavailable(config.Provider.Backend)
		}
	}
	manager, ok := store.(restjobs.Manager)
	if !ok {
		closeLocalStore(store)
		return errors.New("configured job store does not provide worker lifecycle operations")
	}
	closeStore := func() {
		if closer, ok := store.(interface{ CloseStore() error }); ok {
			_ = closer.CloseStore()
		} else {
			store.Close()
		}
	}
	// Repository validation must complete before any listener is opened.
	if workersEnabled {
		if err := config.ValidateRepositoryRoots(); err != nil {
			closeStore()
			return err
		}
	}
	logger := options.Log
	if logger == nil {
		logger = log.Default()
	}
	if signInNote != "" {
		logger.Print(signInNote)
	}
	var localFront *restweb.LocalFront
	if config.WebUI.SetupDirectory != "" {
		if err := restweb.ValidateUIHostname(os.Getenv("FACTORY_UI_HOSTNAME")); err != nil {
			closeStore()
			return err
		}
		localFront = restweb.LocalFrontFromEnvironment()
		if localFront != nil && localFront.SignInNote != "" {
			logger.Print(localFront.SignInNote)
		} else if localFront != nil && localFront.SignInOff {
			logger.Print("sign-in is off for browsers on this computer (FACTORY_SIGN_IN=off)")
		}
	}
	resultsBase := options.ResultsBase
	if workersEnabled && resultsBase == "" {
		resultsBase, err = serverResultsBase()
		if err != nil {
			closeStore()
			return err
		}
	}
	workspaces := make(map[string]restworker.WorkspaceManager, len(config.Repositories))
	workspaceManagers := make(map[string]*restworkspace.Manager, len(config.Repositories))
	if workersEnabled {
		for alias, root := range config.Repositories {
			workspace, err := restworkspace.New(restworkspace.Config{
				RepositoryRoot: root,
				ResultsRoot:    filepath.Join(resultsBase, aliasDirectory(alias), "results"),
				RunGit:         options.WorkspaceGit,
				Now:            options.WorkspaceNow,
			})
			if err != nil {
				closeStore()
				return fmt.Errorf("initialize workspace for repository %q: %w", alias, err)
			}
			workspaces[alias] = workspace
			workspaceManagers[alias] = workspace
		}
	}
	workflowConfig := workflow.DefaultConfig()
	workflowConfig.AutoPublish = false
	workflowConfig.WorktreeParent = ""
	workflowConfig.PipelineChecks = cloneVerificationChecks(config.VerificationChecks)
	if config.ParallelSubtasks != nil && config.ParallelSubtasks.Enabled {
		maxConcurrency := 4
		if config.ParallelSubtasks.MaxConcurrency != nil {
			maxConcurrency = *config.ParallelSubtasks.MaxConcurrency
		}
		workflowConfig.ParallelImplementation = &workflow.ParallelImplementationConfig{Enabled: true, MaxConcurrency: maxConcurrency}
	}
	executor := options.Executor
	if workersEnabled && executor == nil {
		redact, checks := serverChecks(config, store, resultsBase)
		executor, err = restworker.NewFactoryExecutorContext(ctx, restworker.FactoryExecutorConfig{
			Server: config, Workflow: workflowConfig, Workspaces: workspaces, Provider: publisher,
			RecordProviderAttempt:        manager.RecordProviderAttemptForAttempt,
			MarkProviderAttemptUncertain: manager.MarkProviderAttemptUncertainForAttempt,
			RecordVerificationEvidence:   manager.RecordVerificationEvidenceForAttempt,
			RecordProgress:               manager.RecordProgressForAttempt,
			ChangedFiles:                 remoteChangesEvidence,
			RedactCheckOutput:            redact,
			ProjectChecks:                checks,
		})
		if err != nil {
			closeStore()
			return fmt.Errorf("initialize REST workflow executor: %w", err)
		}
	}
	var scheduleDispatcher restjobs.ScheduleKindDispatcher
	if dispatcher, ok := store.(restjobs.ScheduleKindDispatcher); ok {
		scheduleDispatcher = dispatcher
	}
	var ready atomic.Bool
	var readyCheck func(context.Context) error
	var coordinator *restworker.Coordinator
	if probe, ok := store.(interface{ Ping(context.Context) error }); ok {
		readyCheck = probe.Ping
	}
	var reconcileProvider func(context.Context, string) error
	if workersEnabled {
		reconcileProvider = func(requestCtx context.Context, id string) error {
			recoveryStore, ok := store.(providerReconciliationStore)
			if !ok || publisher == nil {
				return restjobs.ErrInvalidTransition
			}
			reconciler, ok := publisher.(restprovider.Reconciler)
			if !ok {
				return restjobs.ErrInvalidTransition
			}
			factoryExecutor, ok := executor.(*restworker.FactoryExecutor)
			if !ok {
				return restjobs.ErrInvalidTransition
			}
			job, getErr := recoveryStore.Get(id)
			if getErr != nil {
				return getErr
			}
			attempt, attemptErr := recoveryStore.ProviderAttempt(id)
			if errors.Is(attemptErr, restjobs.ErrInvalidTransition) && job.Provider != nil {
				attempt = restjobs.ProviderAttempt{Provider: job.Provider.Provider, Repository: job.Provider.Repository, Branch: job.Provider.Branch, Commit: job.Provider.Commit}
				attemptErr = nil
			}
			if errors.Is(attemptErr, restjobs.ErrInvalidTransition) {
				return restjobs.ErrInvalidTransition
			}
			if attemptErr != nil {
				return attemptErr
			}
			if observation, observationErr := recoveryStore.ProviderObservation(id); observationErr == nil {
				if observation.Outcome.Provider != attempt.Provider || observation.Outcome.Repository != attempt.Repository || observation.Outcome.Branch != attempt.Branch || observation.Outcome.Commit != attempt.Commit {
					return restjobs.ErrInvalidTransition
				}
				return nil
			} else if !errors.Is(observationErr, restjobs.ErrInvalidTransition) {
				return observationErr
			}
			if job.Status != restjobs.StatusFailed && (job.Status != restjobs.StatusRunning || !recoveryStore.RecoveryNeeded(id)) {
				return restjobs.ErrInvalidTransition
			}
			if job.Status == restjobs.StatusFailed && job.Provider != nil {
				return restjobs.ErrInvalidTransition
			}
			outcome, reconcileErr := factoryExecutor.ReconcileInterruptedProvider(requestCtx, job, attempt, reconciler)
			if reconcileErr != nil {
				return restjobs.ErrInvalidTransition
			}
			if err := recoveryStore.ObserveProviderOutcome(id, outcome); err != nil {
				return restjobs.ErrInvalidTransition
			}
			return nil
		}
	}
	dashboardOperatorID := ""
	if config.WebUI.Enabled {
		dashboardOperatorID = config.WebUI.OperatorID
	}
	var webhook restapi.GitHubWebhookConfig
	if config.GitHubWebhook.Enabled() {
		if _, ok := store.(restjobs.GitHubIssueWebhookStore); !ok {
			closeStore()
			return errors.New("configured job store does not support GitHub webhook admission")
		}
		secret, secretErr := restserver.LoadWebhookSecret(config.GitHubWebhook.SecretFile)
		if secretErr != nil {
			closeStore()
			return errors.New("configured GitHub webhook secret is unavailable")
		}
		webhook = restapi.GitHubWebhookConfig{
			Secret: secret.Value(), TriggerLabel: config.GitHubWebhook.TriggerLabel,
			Sources: cloneStringMap(config.GitHubWebhook.Sources), Owners: cloneStringMap(config.GitHubWebhook.Owners),
			Generations: make(map[string]int64, len(config.GitHubWebhook.Sources)),
		}
		for source, expectedGeneration := range config.GitHubWebhook.Generations {
			ownerStore, supported := store.(interface {
				GetIntakeOwner(context.Context, string, string) (restjobs.IntakeOwner, error)
			})
			if !supported {
				closeStore()
				return errors.New("configured job store does not support intake-owner registration")
			}
			owner, ownerErr := ownerStore.GetIntakeOwner(ctx, source, config.GitHubWebhook.TriggerLabel)
			if ownerErr != nil || owner.Kind != restjobs.IntakeOwnerWebhook || owner.Generation != expectedGeneration {
				closeStore()
				return errors.New("configured GitHub webhook intake-owner registration is missing or mismatched")
			}
			webhook.Generations[source] = expectedGeneration
		}
	}
	var workerHandler http.Handler
	var workerTLS *tls.Config
	var workerMappings *restserver.WorkerMappingRegistry
	if config.WorkerListener != nil {
		sessionStore, ok := store.(restjobs.WorkerSessionStore)
		if !ok {
			closeStore()
			return errors.New("configured SQL store does not support worker sessions")
		}
		workerHandler, err = restserver.NewWorkerListenerHandler(*config.WorkerListener, sessionStore, func() bool {
			if !ready.Load() {
				return false
			}
			if readyCheck == nil {
				return true
			}
			probeCtx, cancelProbe := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancelProbe()
			return readyCheck(probeCtx) == nil
		}, logger)
		if err != nil {
			closeStore()
			return err
		}
		if config.WorkerListener.MappingFile != "" {
			mappingStore, ok := store.(restserver.WorkerMappingRegistryStore)
			if !ok {
				closeStore()
				return errors.New("configured SQL store does not support worker mapping registry")
			}
			workerMappings, err = restserver.NewWorkerMappingRegistry(config.WorkerListener.MappingFile, mappingStore)
			if err == nil {
				err = workerMappings.Reload(ctx)
			}
			if err != nil {
				closeStore()
				return errors.New("worker mapping file is invalid or unavailable")
			}
			mappingLookup, ok := store.(restserver.WorkerMappingLookup)
			if !ok {
				closeStore()
				return errors.New("configured SQL store does not support worker mapping lookup")
			}
			if handler, ok := workerHandler.(*restserver.WorkerListenerHandler); ok {
				handler.SetMappingLookup(mappingLookup)
			}
		}
		workerTLS, err = restserver.NewWorkerListenerTLS(*config.WorkerListener)
		if err != nil {
			closeStore()
			return err
		}
	}
	var mappingStatus func() restserver.WorkerMappingStatus
	if workerMappings != nil {
		mappingStatus = workerMappings.Status
	}
	var remoteWorkerAPI *restapi.RemoteWorkerAPIConfig
	if config.RemoteWorkerAPI != nil && config.RemoteWorkerAPI.Enabled {
		remoteStore, supported := store.(restapi.RemoteWorkerStore)
		if !supported {
			closeStore()
			return errors.New("configured PostgreSQL store does not support remote Worker attempts")
		}
		secret, secretErr := restserver.LoadRemoteWorkerSecret(config.RemoteWorkerAPI.SecretFile)
		if secretErr != nil {
			closeStore()
			return errors.New("configured remote Worker API secret is unavailable")
		}
		policies := make(map[string]restjobs.RemotePublicationPolicy)
		if config.Provider.Backend != "" {
			for alias := range config.Provider.Repositories {
				policies[alias] = config.Provider.RemotePublicationPolicy(alias)
			}
		}
		remoteWorkerAPI = &restapi.RemoteWorkerAPIConfig{Authenticate: secret.Authenticate, Store: remoteStore, PublicationPolicies: policies, HashCode: secret.Hash, ClientAddress: localFront.ClientAddress}
		if file := config.RemoteWorkerAPI.CertificateFile; file != "" {
			// Read each time, because a certificate is renewed while the server runs.
			remoteWorkerAPI.Certificate = func() (string, error) { return restserver.CertificateFingerprint(file) }
		}
	}
	objects, err := config.OpenFileStore()
	if err != nil {
		closeStore()
		return err
	}
	if objects != nil {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		if objects.Check(probe) != nil {
			logger.Print("warning: file store unavailable; job downloads may fail")
		}
		cancel()
	}
	githubReviewer, _ := publisher.(*restprovider.GitHubPublisher)
	gitlabReviewer, _ := publisher.(*restprovider.GitLabPublisher)
	apiHandler, err := restapi.New(manager, key, restapi.Config{
		MaxRequestBodyBytes: config.Limits.RequestBodyBytes,
		MaxTaskBytes:        config.Limits.TaskBytes,
		RepositoryAliases:   repositoryAliases(config.Repositories),
		DashboardOperatorID: dashboardOperatorID,
		ProviderBackend:     config.Provider.Backend,
		ProviderRepository:  config.Provider.RemotePublicationPolicy,
		GitHubReviewer:      githubReviewer,
		GitLabReviewer:      gitlabReviewer,
		LivePeople: func() []restapi.Person {
			people := principalPeople(config.Principals)
			for i, p := range people {
				if p.ID == dashboardOperatorID {
					if accounts != nil {
						people[i].AccountName = accounts.AdminName()
					} else if passwords != nil {
						people[i].AccountName = passwords.AdminName()
					}
				}
			}
			if accounts != nil {
				for _, teammate := range accounts.Teammates() {
					people = append(people, restapi.Person{ID: teammate.PrincipalID, Name: teammate.Name, Role: "submitter", Enabled: teammate.Enabled})
				}
			}
			return people
		},
		GitHubWebhook:   webhook,
		RemoteWorkerAPI: remoteWorkerAPI,
		ModelKeysFile:   modelKeysFile,
		ModelKeySecret:  modelKeySecret,
		PhoneAlertsFile: func() string {
			if modelKeysFile != "" {
				return filepath.Join(config.WebUI.SetupDirectory, "phone-alerts.json")
			}
			return ""
		}(),
		BrowserPushFile: func() string {
			if modelKeysFile != "" {
				return filepath.Join(config.WebUI.SetupDirectory, "browser-push.json")
			}
			return ""
		}(),
		// Connected projects need a remote Worker: the in-process executor cannot
		// clone them, so they are offered only when the Worker API is on and no
		// in-process workers would claim them.
		GitHubProjectsRemote: remoteWorkerAPI != nil && !config.WorkersEnabledValue(),
		GitHubTokenFile:      connectedGitHubFile(config, modelKeysFile, "github-token.json"),
		GitHubProjectsFile:   connectedGitHubFile(config, modelKeysFile, "projects.json"),
		GitLinkProjectsFile: func() string {
			if config.WebUI.SetupDirectory != "" {
				return filepath.Join(config.WebUI.SetupDirectory, "git-projects.json")
			}
			return ""
		}(),
		FileStore: objects,
		DownloadsDir: func() string {
			if config.WebUI.SetupDirectory != "" {
				return filepath.Join(config.WebUI.SetupDirectory, "downloads")
			}
			return ""
		}(),
		HelperInProcess: workersEnabled,
		HarnessSettingsFile: func() string {
			if config.WebUI.SetupDirectory != "" {
				return filepath.Join(config.WebUI.SetupDirectory, "harness-settings.json")
			}
			return ""
		}(),
		RequireWorkerReadiness: config.WebUI.SetupDirectory != "",
		ExecutionReady: func() bool {
			if config.WebUI.SetupDirectory == "" || localFront != nil && localFront.SignInOff {
				return true
			}
			return accounts.Ready()
		},
		CancelJob: func(requestCtx context.Context, id string) (restjobs.Snapshot, error) {
			if err := requestCtx.Err(); err != nil {
				return restjobs.Snapshot{}, restjobs.ErrInvalidTransition
			}
			if coordinator == nil {
				return manager.Cancel(id)
			}
			return coordinator.RequestCancel(id)
		},
		ResolveInterrupted: func(requestCtx context.Context, id string, disposition restjobs.InterruptedDisposition) error {
			if err := requestCtx.Err(); err != nil {
				return restjobs.ErrInvalidTransition
			}
			recoveryStore, ok := store.(interruptedDispositionStore)
			if !ok {
				return restjobs.ErrInvalidTransition
			}
			if !recoveryStore.RecoveryNeeded(id) {
				return restjobs.ErrInvalidTransition
			}
			return recoveryStore.ResolveInterrupted(id, disposition)
		},
		ReconcileProvider:   reconcileProvider,
		WorkerMappingStatus: mappingStatus,
		Ready:               func() bool { return ready.Load() },
		ReadyError: func(requestCtx context.Context) error {
			if !ready.Load() {
				return errors.New("server not initialized")
			}
			probeCtx, cancel := context.WithTimeout(requestCtx, 2*time.Second)
			defer cancel()
			if readyCheck != nil {
				if err := readyCheck(probeCtx); err != nil {
					return err
				}
			}
			if publisher != nil {
				if err := publisher.Ping(probeCtx); err != nil {
					return err
				}
			}
			return nil
		},
	})
	if err != nil {
		closeStore()
		return err
	}

	startupSweepCtx, cancelStartupSweep := context.WithTimeout(ctx, sweepTimeout)
	for _, workspace := range workspaceManagers {
		if report := workspace.SweepContext(startupSweepCtx); len(report.Errors) > 0 {
			logCleanup(logger, len(report.Errors))
		}
		if startupSweepCtx.Err() != nil {
			break
		}
	}
	cancelStartupSweep()
	sweepCtx, cancelSweep := context.WithCancel(context.Background())
	defer cancelSweep()
	sweepDone := make(chan struct{})
	go sweepWorkspaces(sweepCtx, sweepDone, workspaceManagers, logger, options.SweepInterval)

	if workersEnabled {
		coordinator, err = restworker.New(manager, executor, restworker.CoordinatorConfig{Workers: config.Limits.Workers, WorkerID: workerID, BootID: bootID})
		if err != nil {
			closeStore()
			return err
		}
	}
	httpHandler := http.Handler(apiHandler)
	if config.WebUI.Enabled {
		mux := http.NewServeMux()
		mux.Handle("/healthz", apiHandler)
		mux.Handle("/readyz", apiHandler)
		mux.Handle("/v1/", apiHandler)
		var ui *restweb.Handler
		if config.WebUI.SetupDirectory != "" {
			mux.Handle("/ui/setup", restweb.NewSetup(config.WebUI.SetupDirectory, config.WebUI.OperatorID, localFront))
			ui = restweb.NewWithSetup(apiHandler, config.WebUI.OperatorID, accounts, localFront, signInProviders...)
		} else {
			ui = restweb.New(apiHandler, config.WebUI.OperatorID, passwords)
		}
		if sessions, ok := store.(restjobs.DashboardSessionStore); ok {
			if err := ui.KeepSessions(sessions); err != nil {
				closeStore()
				return err
			}
		}
		if keys, ok := store.(restjobs.AgentKeyStore); ok {
			ui.KeepAgentKeys(keys)
		}
		mux.Handle("/", ui)
		if config.WebUI.LocalReadOnlyPreview {
			threadStore, _ := store.(restjobs.ThreadStore)
			access, _ := store.(restjobs.ProjectAccessStore)
			mux.Handle("/ui/preview", restweb.NewLocalPreview(manager, threadStore, access))
		}
		httpHandler = mux
	}
	server := &http.Server{
		Handler:           httpHandler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    maxHeaderBytes,
	}
	server.RegisterOnShutdown(apiHandler.EndThreadEvents)
	listen := options.Listen
	if listen == nil {
		listen = net.Listen
	}
	listener, err := listen("tcp", config.ListenAddress)
	if err != nil {
		shutdownCtx, cancel := newShutdownContext(options.ShutdownTimeout)
		defer cancel()
		cancelSweep()
		_ = waitForSweep(shutdownCtx, sweepDone)
		if coordinator != nil {
			_ = coordinator.Shutdown(shutdownCtx)
		}
		closeStore()
		if errors.Is(err, syscall.EADDRINUSE) {
			return errors.New("listen for REST server: address already in use")
		}
		return errors.New("listen for REST server")
	}
	var workerListener net.Listener
	var workerServer *http.Server
	if workerHandler != nil {
		listenWorker := options.ListenWorker
		if listenWorker == nil {
			listenWorker = func(network, address string, tlsConfig *tls.Config) (net.Listener, error) {
				listener, err := net.Listen(network, address)
				if err != nil {
					return nil, err
				}
				return tls.NewListener(listener, tlsConfig), nil
			}
		}
		workerListener, err = listenWorker("tcp", config.WorkerListener.ListenAddress, workerTLS)
		if err != nil {
			_ = listener.Close()
			cancelSweep()
			shutdownCtx, cancel := newShutdownContext(options.ShutdownTimeout)
			defer cancel()
			_ = waitForSweep(shutdownCtx, sweepDone)
			if coordinator != nil {
				_ = coordinator.Shutdown(shutdownCtx)
			}
			closeStore()
			return errors.New("listen for worker identity API")
		}
		workerServer = &http.Server{Handler: workerHandler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: maxHeaderBytes}
	}
	serveDone := make(chan error, 2)
	go func() { serveDone <- server.Serve(listener) }()
	scheduleCtx, cancelSchedules := context.WithCancel(context.Background())
	scheduleDone := make(chan struct{})
	go dispatchSchedules(scheduleCtx, scheduleDone, gatedScheduleDispatcher{scheduleDispatcher, apiHandler.CanExecute}, options.SchedulePoll, logger)
	alertsDone := make(chan struct{})
	go apiHandler.RunPhoneAlerts(scheduleCtx, alertsDone, options.PhoneAlertPoll, logger)
	intakeDone := make(chan struct{})
	go apiHandler.RunIssueIntake(scheduleCtx, intakeDone, logger)
	startsDone := make(chan struct{})
	go apiHandler.RunPendingStarts(scheduleCtx, startsDone)
	reviewsDone := make(chan struct{})
	go apiHandler.RunMergedReviews(scheduleCtx, reviewsDone)
	deliveriesDone := make(chan struct{})
	go recoverDeliveries(scheduleCtx, deliveriesDone, store, logger)
	filesDone := make(chan struct{})
	files, _ := store.(restjobs.FileRegistry)
	go cleanFiles(scheduleCtx, filesDone, files, objects, logger, config.WorkCopyDays)
	notesDone := make(chan struct{})
	go dropEndedNotes(scheduleCtx, notesDone, store, logger, time.Hour)
	if workerServer != nil {
		go func() { serveDone <- workerServer.Serve(workerListener) }()
	}
	ready.Store(true)
	logger.Printf("REST server ready; persistence backend: %s", config.Persistence.Backend)
	signals := make(chan os.Signal, 1)
	if workerMappings != nil {
		signal.Notify(signals, syscall.SIGHUP)
		defer signal.Stop(signals)
	}
	var serveErr error
	serving := true
	for serving {
		select {
		case <-ctx.Done():
			serving = false
		case <-signals:
			if workerMappings != nil {
				if reloadErr := workerMappings.Reload(ctx); reloadErr != nil {
					logger.Printf("worker identity mapping reload rejected")
				}
			}
		case err := <-serveDone:
			if !errors.Is(err, http.ErrServerClosed) {
				serveErr = errors.New("serve REST listener")
			}
			serving = false
		}
	}
	shutdownCtx, cancel := newShutdownContext(options.ShutdownTimeout)
	defer cancel()
	ready.Store(false)
	cancelSchedules()
	var workerDone chan error
	if coordinator != nil {
		workerDone = make(chan error, 1)
		go func() { workerDone <- coordinator.Shutdown(shutdownCtx) }()
	}
	cancelSweep()
	sweepErr := waitForSweep(shutdownCtx, sweepDone)
	scheduleErr := waitForSweep(shutdownCtx, scheduleDone)
	if reviewsErr := waitForSweep(shutdownCtx, reviewsDone); scheduleErr == nil {
		scheduleErr = reviewsErr
	}
	if startsErr := waitForSweep(shutdownCtx, startsDone); scheduleErr == nil {
		scheduleErr = startsErr
	}
	if alertsErr := waitForSweep(shutdownCtx, alertsDone); scheduleErr == nil {
		scheduleErr = alertsErr
	}
	if intakeErr := waitForSweep(shutdownCtx, intakeDone); scheduleErr == nil {
		scheduleErr = intakeErr
	}
	if err := waitForSweep(shutdownCtx, deliveriesDone); scheduleErr == nil {
		scheduleErr = err
	}
	if filesErr := waitForSweep(shutdownCtx, filesDone); scheduleErr == nil {
		scheduleErr = filesErr
	}
	if err := waitForSweep(shutdownCtx, notesDone); scheduleErr == nil {
		scheduleErr = err
	}
	var httpServers []*http.Server
	httpServers = append(httpServers, server)
	if workerServer != nil {
		httpServers = append(httpServers, workerServer)
	}
	httpShutdownErrors := shutdownHTTPServers(shutdownCtx, httpServers...)
	var shutdownErr, workerShutdownErr error
	if len(httpShutdownErrors) > 0 {
		shutdownErr = httpShutdownErrors[0]
	}
	if len(httpShutdownErrors) > 1 {
		workerShutdownErr = httpShutdownErrors[1]
	}
	var workerErr error
	if workerDone != nil {
		select {
		case workerErr = <-workerDone:
		case <-shutdownCtx.Done():
			workerErr = shutdownCtx.Err()
		}
	}
	closeStore()
	if serveErr != nil {
		return serveErr
	}
	if shutdownErr != nil {
		return fmt.Errorf("shut down REST HTTP server: %w", shutdownErr)
	}
	if workerShutdownErr != nil {
		return fmt.Errorf("shut down worker identity API: %w", workerShutdownErr)
	}
	if workerErr != nil {
		return fmt.Errorf("shut down REST workers: %w", workerErr)
	}
	if sweepErr != nil {
		return fmt.Errorf("stop REST workspace sweeper: %w", sweepErr)
	}
	if scheduleErr != nil {
		return fmt.Errorf("stop REST schedule dispatcher: %w", scheduleErr)
	}
	return nil
}

func cloneStringMap(values map[string]string) map[string]string {
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

func processBootIDWithReader(reader io.Reader) (string, error) {
	var value [16]byte
	if _, err := io.ReadFull(reader, value[:]); err != nil {
		return "", errors.New("generate worker boot ID: secure random source unavailable")
	}
	return hex.EncodeToString(value[:]), nil
}

// principalPeople names each configured principal for the API. It carries no
// token file.
func principalPeople(principals []restserver.PrincipalConfig) []restapi.Person {
	people := make([]restapi.Person, 0, len(principals))
	for _, principal := range principals {
		people = append(people, restapi.Person{ID: principal.ID, Name: principal.DisplayName, Role: principal.Role, Enabled: principal.Enabled})
	}
	return people
}

func shutdownHTTPServers(ctx context.Context, servers ...*http.Server) []error {
	errorsByServer := make([]error, len(servers))
	var wg sync.WaitGroup
	for i, server := range servers {
		wg.Add(1)
		go func(i int, server *http.Server) {
			defer wg.Done()
			errorsByServer[i] = server.Shutdown(ctx)
			if errorsByServer[i] != nil {
				_ = server.Close()
			}
		}(i, server)
	}
	wg.Wait()
	return errorsByServer
}

func newShutdownContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = defaultShutdownTimeout
	}
	return context.WithTimeout(context.Background(), timeout)
}

func waitForSweep(ctx context.Context, done <-chan struct{}) error {
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func cloneVerificationChecks(checks [][]string) [][]string {
	cloned := make([][]string, len(checks))
	for i, check := range checks {
		cloned[i] = append([]string(nil), check...)
	}
	return cloned
}

func serverResultsBase() (string, error) {
	stateHome := os.Getenv("XDG_STATE_HOME")
	if stateHome == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("find state directory: %w", err)
		}
		stateHome = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(stateHome) {
		return "", errors.New("XDG_STATE_HOME must be absolute")
	}
	return filepath.Join(stateHome, "factory", "rest-server"), nil
}

func aliasDirectory(alias string) string {
	digest := sha256.Sum256([]byte(alias))
	return hex.EncodeToString(digest[:])
}

func repositoryAliases(repositories map[string]string) map[string]struct{} {
	aliases := make(map[string]struct{}, len(repositories))
	for alias := range repositories {
		aliases[alias] = struct{}{}
	}
	return aliases
}

func dispatchSchedules(ctx context.Context, done chan<- struct{}, dispatcher restjobs.ScheduleBatchDispatcher, interval time.Duration, logger *log.Logger) {
	defer close(done)
	if dispatcher == nil {
		return
	}
	if interval <= 0 {
		interval = time.Second
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	backoff := interval
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			workCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			err := dispatcher.DispatchDueScheduleOccurrences(workCtx, time.Now().UTC(), maxScheduleDispatchBatch)
			cancel()
			if err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
				logger.Printf("REST schedule dispatch failed; durable cursor will be retried")
				if backoff < 30*time.Second {
					backoff *= 2
					if backoff > 30*time.Second {
						backoff = 30 * time.Second
					}
				}
			} else {
				backoff = interval
			}
			timer.Reset(backoff)
		}
	}
}

// gatedScheduleDispatcher holds work for any agent back until one is ready. Work pinned to an agent
// waits in the queue and says why, and a teammate's ticket needs no agent at all.
type gatedScheduleDispatcher struct {
	store restjobs.ScheduleKindDispatcher
	ready func() bool
}

func (d gatedScheduleDispatcher) DispatchDueScheduleOccurrences(ctx context.Context, now time.Time, limit int) error {
	if d.store == nil {
		return nil
	}
	kinds := []string{"person", "agent"}
	if d.ready() {
		kinds = append(kinds, "automatic")
	}
	return d.store.DispatchDueScheduleKinds(ctx, now, limit, kinds)
}

const maxScheduleDispatchBatch = 32

func recoverDeliveries(ctx context.Context, done chan<- struct{}, store restjobs.Store, logger *log.Logger) {
	defer close(done)
	pg, ok := store.(*restjobs.PostgresStore)
	if !ok {
		return
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if err := pg.RecoverDeliveries(ctx); err != nil && ctx.Err() == nil && logger != nil {
			logger.Print("could not recover interrupted deliveries")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func sweepWorkspaces(ctx context.Context, done chan<- struct{}, managers map[string]*restworkspace.Manager, logger *log.Logger, interval time.Duration) {
	defer close(done)
	if interval <= 0 {
		interval = sweepInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, sweepTimeout)
			for _, manager := range managers {
				if report := manager.SweepContext(sweepCtx); len(report.Errors) > 0 {
					logCleanup(logger, len(report.Errors))
				}
				if sweepCtx.Err() != nil {
					break
				}
			}
			cancel()
		}
	}
}

func logCleanup(logger *log.Logger, count int) {
	if logger != nil {
		logger.Printf("REST workspace cleanup retained or skipped %d item(s)", count)
	}
}
