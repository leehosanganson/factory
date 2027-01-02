package restjobs

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
)

// Ticket creates a Todo without a run, except when PlanAgent or StartTasks starts an agent in the same transaction.
// Its first Job runs Task in Repository once an agent is assigned.
type Ticket struct {
	Tasks      []InitialTask `json:"tasks,omitempty"`
	StartTasks bool          `json:"start_tasks,omitempty"`
	GitHub     *GitHubIssue  `json:"-"`
	Backlog    bool          `json:"backlog,omitempty"`
	Criteria   []string      `json:"criteria,omitempty"`
	Repository string        `json:"repository"`
	Task       string        `json:"task"`
	// Owner is the person responsible; empty leaves the ticket unassigned.
	Owner string `json:"owner,omitempty"`
	// Via names the connected agent that filed the ticket for its submitter; see Thread.Via.
	Via string `json:"via,omitempty"`
	// Sessions limits the Thread's Jobs to session-capable Workers, as AdmitSessionThreadAs does.
	// Only the PostgreSQL store records it.
	Sessions bool `json:"-"`
	// These internal fields bind a new ticket and its goal in one admission.
	PlanGoal     string `json:"plan_goal,omitempty"`
	PlanAgent    string `json:"plan_agent,omitempty"`
	ProposalGoal string `json:"proposal_goal,omitempty"`
	Proposal     string `json:"proposal,omitempty"`
	GoalOperator bool   `json:"-"`
}

// AgentAssignment is the result of assigning an agent to a Thread. Job is the run
// the assignment started, or nil when it only pinned or cleared the agent.
type AgentAssignment struct {
	Thread   ThreadSnapshot
	Job      *Snapshot
	Replayed bool
}

// sqliteNextSequenceSQL allocates the next SQLite queue position. Tickets take listing positions
// from the same sequence, so a Job never shares a position with a ticket.
const sqliteNextSequenceSQL = `SELECT MAX(COALESCE((SELECT MAX(queue_sequence) FROM factory_jobs),0),COALESCE((SELECT MAX(list_sequence) FROM factory_threads),0))+1`

// ticketEnvelope is the stored idempotency record of a ticket. It decodes as an empty
// Request, so replaying its key as a Thread with a run is an idempotency conflict.
type ticketEnvelope struct {
	Ticket *Ticket `json:"ticket"`
}

func normalizeTicket(key, principalID string, ticket Ticket, maxTaskBytes int) (string, string, Ticket, error) {
	key, request, err := normalizeAdmission(key, Request{Repository: ticket.Repository, Task: ticket.Task}, maxTaskBytes)
	if err != nil || validatePublicAdmissionKey(key) != nil {
		return "", "", Ticket{}, ErrInvalidInput
	}
	principalID, err = normalizePrincipalID(principalID)
	if err != nil {
		return "", "", Ticket{}, err
	}
	normalized := ticket
	normalized.Criteria, err = normalizeCriteria(ticket.Criteria)
	if err != nil {
		return "", "", Ticket{}, err
	}
	normalized.Repository, normalized.Task = request.Repository, request.Task
	if ticket.Via != "" && !ValidAgentKeyName(ticket.Via) {
		return "", "", Ticket{}, ErrInvalidInput
	}
	if ticket.Owner != "" {
		if normalized.Owner, err = normalizePrincipalID(ticket.Owner); err != nil {
			return "", "", Ticket{}, err
		}
	}
	return key, principalID, normalized, nil
}

func encodeTicket(ticket Ticket) (string, error) {
	encoded, err := json.Marshal(ticketEnvelope{Ticket: &ticket})
	if err != nil {
		return "", ErrInvalidInput
	}
	return string(encoded), nil
}

// sameTicket reports whether a stored idempotency record holds the same ticket input.
func sameTicket(raw string, ticket Ticket, handIn bool) bool {
	var stored ticketEnvelope
	if json.Unmarshal([]byte(raw), &stored) != nil || stored.Ticket == nil {
		return false
	}
	// A hand-in retries by run and file position. Its agent may have a new display name.
	if handIn && stored.Ticket.Via != "" && ticket.Via != "" {
		ticket.Via = stored.Ticket.Via
	}
	return sameTicketInput(*stored.Ticket, ticket)
}

func sameTicketInput(old, ticket Ticket) bool {
	old.Sessions, old.GoalOperator = ticket.Sessions, ticket.GoalOperator
	if ticket.PlanGoal != "" {
		old.Task = ticket.Task
	} // A retry can follow an edit to the goal.
	return reflect.DeepEqual(old, ticket)
}

// normalizeAgentAssignment checks an assignment's actor, optional idempotency key and agent.
func normalizeAgentAssignment(key, actorID, agent string) (string, string, error) {
	actorID, err := normalizePrincipalID(actorID)
	if err != nil {
		return "", "", err
	}
	key = strings.TrimSpace(key)
	if key != "" && (!validText(key, 1, maxKeyBytes, false) || validatePublicAdmissionKey(key) != nil) {
		return "", "", ErrInvalidInput
	}
	if !ValidAgentName(agent) {
		return "", "", ErrInvalidInput
	}
	return key, actorID, nil
}

// ticketRequest is the Job a ticket runs when an agent is assigned. AgentAutomatic
// lets the Controller pick, as an empty request agent does.
func ticketRequest(repository, task, agent string) Request {
	if agent == AgentAutomatic {
		agent = ""
	}
	return Request{Repository: repository, Task: task, Agent: agent}
}

// The idempotency record must distinguish a restore from an assignment that starts work.
// A colon cannot occur in an agent name.
func assignmentIdentity(agent string, start bool) string {
	if !start {
		return "restore:" + agent
	}
	return agent
}

// agentKeyRecord is a remembered agent assignment: the agent it set and the Job it started, if any.
type agentKeyRecord struct {
	agent string
	jobID string
}

// retainedRecordsLocked counts the records the record cap bounds: retained Jobs and tickets with no Job.
func (m *LocalManager) retainedRecordsLocked() int {
	count := len(m.jobs)
	for _, thread := range m.threads {
		if len(thread.jobIDs) == 0 {
			count++
		}
	}
	return count
}

// CreateTicketAs creates a Thread without a direct run. Its key shares the namespace of AdmitThreadAs,
// so replaying a key with the other kind of request is an idempotency conflict.
func (m *LocalManager) CreateTicketAs(idempotencyKey, principalID string, ticket Ticket) (ThreadSnapshot, bool, error) {
	key, principalID, ticket, err := normalizeTicket(idempotencyKey, principalID, ticket, m.config.MaxTaskBytes)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	ticket.Sessions = false
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ThreadSnapshot{}, false, ErrManagerClosed
	}
	if ticket.GitHub != nil {
		if id := m.githubTicketLocked(ticket.GitHub.Key()); id != "" {
			return m.threadSnapshotLocked(m.threads[id]), true, nil
		}
	}
	identity := idempotencyIdentity{principalID: principalID, key: key}
	if threadID, ok := m.threadIdempotency[identity]; ok {
		if thread := m.threads[threadID]; thread != nil {
			if thread.ticket == nil || !sameTicketInput(*thread.ticket, ticket) {
				return ThreadSnapshot{}, false, ErrIdempotencyConflict
			}
			return m.threadSnapshotLocked(thread), true, nil
		}
		delete(m.threadIdempotency, identity)
	}
	if m.retainedRecordsLocked() >= m.config.MaxRecords {
		return ThreadSnapshot{}, false, ErrRegistryFull
	}
	threadID, err := newJobID()
	if err != nil {
		return ThreadSnapshot{}, false, fmt.Errorf("create thread ID: %w", err)
	}
	if ticket.PlanGoal != "" {
		goal, ok := m.goals[ticket.PlanGoal]
		if !ok {
			return ThreadSnapshot{}, false, ErrNotFound
		}
		if err := ticket.checkGoal(goal, principalID); err != nil {
			return ThreadSnapshot{}, false, err
		}
		if m.openPlanLocked(goal.ID) != "" {
			return ThreadSnapshot{}, false, ErrPlanRunning
		}
		m.goalThreads[threadID] = goal.ID
	}
	now := time.Now().UTC()
	m.nextSequence++
	input := ticket
	lines, err := initialCriteria(input.Criteria, principalID, ticket.Via)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	tasks, err := ticket.initialTasks(principalID, false)
	if err != nil {
		return ThreadSnapshot{}, false, err
	}
	input.Tasks = slices.Clone(ticket.Tasks)
	for i, row := range input.Tasks {
		input.Tasks[i].WaitsFor = slices.Clone(row.WaitsFor)
	}
	thread := &threadRecord{tasks: tasks, issueChecked: now, backlog: ticket.Backlog, criteria: lines, id: threadID, submitter: principalID, createdAt: now, task: ticket.Task, repository: ticket.Repository, via: ticket.Via, sequence: m.nextSequence, ticket: &input, position: m.newThreadPositionLocked(now)}
	if ticket.Owner != "" {
		thread.owner, thread.ownerBy, thread.ownerAt = ticket.Owner, principalID, &now
		m.notifyAssignedLocked(threadID, principalID, ticket.Owner, now)
	}
	thread.mark(personOrVia(principalID, ticket.Via))
	m.threads[threadID] = thread
	m.touchThreadLocked(threadID)
	m.threadIdempotency[identity] = threadID
	return m.threadSnapshotLocked(thread), false, nil
}

// Assignment starts idle work. During a run or a question it only selects the agent for the next run.
func assignmentRequest(snapshot ThreadSnapshot, agent string) (Request, bool) {
	if agent == "" || snapshot.Thread.CompletedAt != nil {
		return Request{}, false
	}
	status := snapshot.threadStatus(nil)
	if status != ThreadStatusTodo && status != ThreadStatusDone && !(len(snapshot.Steps) > 0 && status == ThreadStatusNeedsAnswer) {
		return Request{}, false
	}
	return ticketRequest(ThreadRepository(snapshot), snapshot.assignmentTask(), agent), true
}

func (s ThreadSnapshot) assignmentTask() string {
	if s.Thread.Task != "" || len(s.Jobs) == 0 {
		return s.Thread.Task
	}
	return s.Jobs[0].Request.Task
}

// repeatsAssignment reports whether a request without a key names the agent that the ticket already has and that already
// ran. It can be a retry after a lost answer, so it must not start the work again.
func repeatsAssignment(snapshot ThreadSnapshot, key, agent string) bool {
	if key != "" || len(snapshot.Jobs) == 0 || snapshot.PersonalWork() || snapshot.StepTurn() == NobodyTurn || snapshot.Thread.Agent != agent {
		return false
	}
	if agent == AgentAutomatic {
		agent = "" // A Job without a named agent lets the Controller pick.
	}
	jobs := snapshot.inLine("").Jobs // An assignment starts the ticket's own line of work.
	return len(jobs) > 0 && jobs[len(jobs)-1].Request.Agent == agent
}

// ShownAssignment is compared only after locking the ticket. The job ID distinguishes
// successive turns even if the same agent is picked again.
type ShownAssignment struct {
	issueVersion string
	omitted      bool
	Agent        string `json:"agent"`
	Owner        string `json:"owner"`
	Step         string `json:"step"`
	Revision     int64  `json:"revision"`
}

// WithIssueReview carries the person’s review into the same transaction as the displayed assignment.
func (v *ShownAssignment) WithIssueReview(version ...string) *ShownAssignment {
	if len(version) != 1 || version[0] == "" {
		return v
	}
	shown := ShownAssignment{omitted: true}
	if v != nil {
		shown = *v
	}
	shown.issueVersion = version[0]
	return &shown
}

func (v *ShownAssignment) review() []string {
	if v == nil || v.issueVersion == "" {
		return nil
	}
	return []string{v.issueVersion}
}

func expectedAssignment(shown []*ShownAssignment) *ShownAssignment {
	if len(shown) == 0 {
		return nil
	}
	return shown[0]
}

func (s ThreadSnapshot) activeStep() string {
	if n := len(s.Steps); s.StepTurn() == AgentTurn && !s.Steps[n-1].State.Terminal() {
		return s.Steps[n-1].JobID
	}
	return ""
}

func (v *ShownAssignment) matches(s ThreadSnapshot) bool {
	return v == nil || v.omitted || v.Agent == s.Thread.Agent && v.Owner == s.Thread.Owner && v.Step == s.activeStep() && v.Revision == s.Thread.OwnerRevision()
}

// Older callers may omit the assignment only outside an active build or check.
func (v *ShownAssignment) matchesOwnerChange(s ThreadSnapshot) bool {
	return (v != nil && !v.omitted || s.activeStep() == "") && v.matches(s)
}

type AssignmentChange struct {
	NoPublish bool `json:",omitempty"`
	Shown     *ShownAssignment
	Owner     *OwnerChoice
	Restore   bool
	checker   string
	feedback  string
}

func (c AssignmentChange) identity(agent string, start bool) string {
	key := assignmentIdentity(agent, start)
	if c.NoPublish {
		key += "/no-publish"
	}
	if c.checker != "" {
		key += "/check/" + c.checker
		if c.feedback != "" {
			key += fmt.Sprintf("/feedback/%x", sha256.Sum256([]byte(c.feedback)))
		}
	}
	if c.Shown != nil && !c.Shown.omitted || c.Owner != nil {
		data, _ := json.Marshal(c)
		key += "/" + string(data)
	}
	return key
}

func (c AssignmentChange) check(s ThreadSnapshot) error {
	if c.checker != "" && len(s.Steps) > 0 {
		report := s.Steps[len(s.Steps)-1].Report
		if !s.ReviewDecision().SendBack || report != nil && report.Answer == "good" && c.feedback == "" {
			return ErrInvalidTransition
		}
	} else if c.feedback != "" {
		return ErrInvalidTransition
	}
	if s.activeStep() != "" && (c.Shown == nil || c.Shown.omitted) {
		return ErrStepActive
	}
	if c.Owner != nil && c.Shown != nil && c.Shown.Owner != c.Owner.Owner && c.Shown.Revision > 0 && c.Restore {
		if err := (ownerChange{shown: c.Shown, revision: c.Shown.Revision}).check(s, ""); err != nil {
			return ErrInvalidTransition
		}
	}
	if !c.Shown.matches(s) {
		return ErrInvalidTransition
	}
	return nil
}

func (m *LocalManager) AssignThreadAgentAs(id, key, actor string, operator bool, agent string, start bool, issueVersion ...string) (AgentAssignment, error) {
	return m.AssignTicketAs(id, key, actor, operator, agent, start, AssignmentChange{Shown: (*ShownAssignment)(nil).WithIssueReview(issueVersion...)})
}

func (m *LocalManager) AssignTicketAs(id, idempotencyKey, actorID string, operator bool, agent string, start bool, change AssignmentChange) (AgentAssignment, error) {
	key, actorID, err := normalizeAgentAssignment(idempotencyKey, actorID, agent)
	if err != nil {
		return AgentAssignment{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return AgentAssignment{}, ErrManagerClosed
	}
	thread := m.threads[id]
	if thread == nil || !threadOwnerMayChange(actorID, operator, thread.submitter, thread.owner) {
		return AgentAssignment{}, ErrNotFound
	}
	identity := threadJobIdentity{principalID: actorID, threadID: id, key: key}
	if key != "" {
		if record, ok := m.threadAgentKeys[identity]; ok {
			if record.agent != change.identity(agent, start) {
				return AgentAssignment{}, ErrIdempotencyConflict
			}
			result := AgentAssignment{Thread: m.threadSnapshotLocked(thread), Replayed: true}
			if entry := m.jobs[record.jobID]; record.jobID != "" && entry != nil {
				job := cloneSnapshot(entry.snapshot)
				result.Job = &job
			}
			return result, nil
		}
	}
	if thread.completedAt != nil {
		return AgentAssignment{}, ErrThreadClosed
	}
	var started *Snapshot
	current := m.threadSnapshotLocked(thread)
	if err := change.check(current); err != nil {
		return AgentAssignment{}, err
	}
	if current.activeStep() != "" {
		return AgentAssignment{}, ErrStepActive
	}
	request, canStart := assignmentRequest(current, agent)
	deferStart := agent != "" && start && m.blocked(thread)
	run := canStart && start && !repeatsAssignment(current, key, agent)
	if change.NoPublish && (!run || deferStart) {
		return AgentAssignment{}, ErrInvalidTransition
	}
	request.NoPublish = change.NoPublish
	issueVersion := change.Shown.review()
	var pending *PendingStart
	if current.Thread.GitHub != nil && agent != "" && start && len(issueVersion) == 1 {
		previous := thread.issueReviewed
		if err := thread.reviewIssue(issueVersion); err != nil {
			return AgentAssignment{}, err
		}
		defer func() {
			if (run || deferStart) && started == nil && pending == nil {
				thread.issueReviewed, thread.ticket.GitHub = previous, current.Thread.GitHub
			}
		}()
	}
	if deferStart {
		if err := thread.checkIssueStart(""); err != nil {
			return AgentAssignment{}, err
		}
		assignmentID, err := newJobID()
		if err != nil {
			return AgentAssignment{}, err
		}
		pending = &PendingStart{ThreadID: id, Agent: agent, RequestedBy: actorID, AssignmentID: assignmentID}
	} else if run {
		job, err := m.admitMemberLocked(thread, actorID, request)
		if err != nil {
			return AgentAssignment{}, err
		}
		started = &job
	}
	if thread.agent != agent || started != nil || thread.pending != pending {
		thread.mark(Changer{ChangerPerson, actorID})
		m.touchThreadLocked(id)
	}
	thread.pending, thread.reason = pending, ""
	thread.agent = agent
	if change.Owner != nil {
		m.applyOwnerLocked(thread, actorID, ownerChange{OwnerChoice: *change.Owner}, current.Thread)
	}
	if key != "" {
		record := agentKeyRecord{agent: change.identity(agent, start)}
		if started != nil {
			record.jobID = started.ID
		}
		m.threadAgentKeys[identity] = record
	}
	return AgentAssignment{Thread: m.threadSnapshotLocked(thread), Job: started}, nil
}

func (m *LocalManager) admitMemberLocked(thread *threadRecord, submitter string, request Request, key ...string) (Snapshot, error) {
	if err := m.checkMemberStartLocked(thread, request.NoPublish); err != nil {
		return Snapshot{}, err
	}
	jobID, err := newJobID()
	if err != nil {
		return Snapshot{}, fmt.Errorf("create job ID: %w", err)
	}
	created, err := m.enqueueTicketJobLocked(thread, jobID, submitter, request, key...)
	if err != nil {
		return Snapshot{}, err
	}
	m.startedLocked(thread)
	thread.recordStarter(submitter, created.CreatedAt)
	m.jobs[jobID].threadID = thread.id
	if thread.initialJobID == "" {
		thread.backlog = false
		thread.startedAt = nil
		thread.initialJobID = jobID
	}
	thread.jobIDs = append(thread.jobIDs, jobID)
	return created, nil
}

func (m *LocalManager) enqueueTicketJobLocked(thread *threadRecord, jobID, submitter string, request Request, key ...string) (Snapshot, error) {
	if thread.ticket != nil {
		var previous Request
		if thread.ticket.GitHub != nil && len(thread.jobIDs) > 0 {
			previous = m.jobs[thread.jobIDs[len(thread.jobIDs)-1]].snapshot.Request
		}
		if err := thread.ticket.GitHub.freeze(&request, thread.issueReviewed, thread.repository, thread.task, previous); err != nil {
			return Snapshot{}, err
		}
	}
	if len(m.queue) >= m.config.QueueCapacity {
		return Snapshot{}, ErrQueueFull
	}
	now := time.Now().UTC()
	created := Snapshot{ID: jobID, Submitter: submitter, Line: request.line, Request: request, Status: StatusQueued, CreatedAt: now, UpdatedAt: now}
	entry := &job{snapshot: created, sequence: m.nextSequence + 1}
	initialEvent := Event{Type: "queued", Message: "Job admitted"}
	var identity string
	if len(key) > 0 {
		identity = key[0]
		initialEvent.Message = "Job admitted to Thread"
	}
	recordCharge := recordBytes(request, identity, submitter) + threadRecordOverheadBytes
	if !m.makeThreadRoomLocked(recordCharge+eventBytes(initialEvent), m.jobs[thread.initialJobID]) {
		return Snapshot{}, ErrRegistryFull
	}
	entry.accountedBytes = recordCharge
	m.registryBytes += recordCharge
	m.nextSequence++
	m.jobs[jobID] = entry
	if !m.appendEventLocked(entry, initialEvent.Type, initialEvent.Message) {
		delete(m.jobs, jobID)
		m.registryBytes -= entry.accountedBytes
		m.nextSequence--
		return Snapshot{}, ErrRegistryFull
	}
	m.queue = append(m.queue, jobID)
	m.signalLocked()
	return cloneSnapshot(created), nil
}
