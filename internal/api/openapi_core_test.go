package restapi

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func isOpenAPI3Version(version string) bool {
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if part == "" {
			return false
		}
		for _, digit := range part {
			if digit < '0' || digit > '9' {
				return false
			}
		}
	}
	major, err := strconv.Atoi(parts[0])
	return err == nil && major == 3
}

func TestRemoteWorkerOpenAPIContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "openapi", "rest-api-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			SecuritySchemes map[string]json.RawMessage `json:"securitySchemes"`
			Schemas         map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	for route, wantID := range map[string]string{
		"/v1/worker/cleanup":                 "workerCleanup",
		"/v1/worker/delivery":                "workerDelivery",
		"/v1/worker/attempts/{id}/download":  "recordWorkerDownload",
		"/v1/worker/probe":                   "probeWorker",
		"/v1/worker/claims":                  "claimWorkerJob",
		"/v1/worker/attempts/{id}/heartbeat": "heartbeatWorkerAttempt",
		"/v1/worker/attempts/{id}/finish":    "finishWorkerAttempt",
	} {
		var operation struct {
			OperationID string                `json:"operationId"`
			Security    []map[string][]string `json:"security"`
		}
		raw, ok := document.Paths[route]["post"]
		if !ok || json.Unmarshal(raw, &operation) != nil || operation.OperationID != wantID {
			t.Errorf("OpenAPI POST %s operation=%s, want operationId %q", route, raw, wantID)
			continue
		}
		if len(operation.Security) != 1 {
			t.Errorf("OpenAPI POST %s security=%v, want remote Worker bearer auth only", route, operation.Security)
			continue
		}
		if _, ok := operation.Security[0]["remoteWorkerBearer"]; !ok {
			t.Errorf("OpenAPI POST %s does not use remoteWorkerBearer: %v", route, operation.Security)
		}
	}
	if _, ok := document.Components.SecuritySchemes["remoteWorkerBearer"]; !ok {
		t.Error("OpenAPI missing remoteWorkerBearer security scheme")
	}
	for _, name := range []string{"RemoteWorkerClaimRequest", "RemoteWorkerClaimResponse", "RemoteWorkerAttempt", "RemoteWorkerAttemptRequest", "RemoteWorkerFinishRequest", "RemoteWorkerEvidence", "WorkerDeliveryRequest", "WorkerDeliveryResponse", "WorkerDeliveryTask", "WorkerDownloadRequest", "WorkCopy"} {
		if _, ok := document.Components.Schemas[name]; !ok {
			t.Errorf("OpenAPI missing %s schema", name)
		}
	}
	for _, name := range []string{"JobSnapshot", "JobSummary", "JobRequest", "CreateJobResponse", "CreateThreadResponse"} {
		schema, ok := document.Components.Schemas[name]
		if !ok {
			t.Errorf("OpenAPI missing public %s schema", name)
			continue
		}
		if bytes.Contains(schema, []byte("owner_token")) {
			t.Errorf("public %s schema exposes remote Worker owner_token", name)
		}
	}
}

func TestOpenAPIRouteInventory(t *testing.T) {
	specPath := filepath.Join("..", "..", "docs", "openapi", "rest-api-v1.json")
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read OpenAPI spec %s: %v", specPath, err)
	}

	var document map[string]json.RawMessage
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI spec %s: invalid JSON: %v", specPath, err)
	}
	if document == nil {
		t.Fatalf("decode OpenAPI spec %s: root must be a JSON object", specPath)
	}

	var openapiVersion string
	if err := json.Unmarshal(document["openapi"], &openapiVersion); err != nil || !isOpenAPI3Version(openapiVersion) {
		t.Fatalf("OpenAPI spec %s: openapi must be a version in the 3.x.y series, got %q", specPath, openapiVersion)
	}

	var info map[string]json.RawMessage
	if err := json.Unmarshal(document["info"], &info); err != nil || info == nil {
		t.Fatalf("OpenAPI spec %s: info must be an object", specPath)
	}
	for _, field := range []string{"title", "version"} {
		var value string
		if err := json.Unmarshal(info[field], &value); err != nil || strings.TrimSpace(value) == "" {
			t.Fatalf("OpenAPI spec %s: info.%s must be a non-empty string", specPath, field)
		}
	}

	var paths map[string]json.RawMessage
	if err := json.Unmarshal(document["paths"], &paths); err != nil || paths == nil {
		t.Fatalf("OpenAPI spec %s: paths must be an object", specPath)
	}

	want := map[string]string{
		"POST /v1/worker/attempts/{id}/provider-intent":  "recordRemoteProviderIntent",
		"POST /v1/worker/attempts/{id}/live-notes/take":  "takeLiveNotes",
		"POST /v1/worker/attempts/{id}/live-notes/ack":   "acknowledgeLiveNotes",
		"POST /v1/worker/attempts/{id}/live-notes/close": "closeLiveNotes",
		"GET /healthz":                              "healthCheck",
		"GET /readyz":                               "readinessCheck",
		"GET /v1/jobs":                              "listJobs",
		"POST /v1/jobs":                             "createJob",
		"POST /v1/webhooks/github/issues":           "receiveGitHubIssueWebhook",
		"GET /v1/threads":                           "listThreads",
		"GET /v1/worker-sessions":                   "listWorkerSessions",
		"POST /v1/worker/probe":                     "probeWorker",
		"POST /v1/worker/claims":                    "claimWorkerJob",
		"POST /v1/worker/attempts/{id}/heartbeat":   "heartbeatWorkerAttempt",
		"POST /v1/worker/attempts/{id}/finish":      "finishWorkerAttempt",
		"POST /v1/threads":                          "createThread",
		"GET /v1/schedules":                         "listSchedules",
		"POST /v1/schedules":                        "createSchedule",
		"GET /v1/schedules/{id}":                    "getSchedule",
		"GET /v1/schedules/{id}/runs":               "listScheduleRuns",
		"GET /v1/schedules/{id}/history":            "getScheduleHistory",
		"POST /v1/schedules/{id}/run":               "runScheduleNow",
		"PATCH /v1/schedules/{id}":                  "mutateSchedule",
		"DELETE /v1/schedules/{id}":                 "removeSchedule",
		"GET /v1/threads/{id}":                      "getThread",
		"GET /v1/notifications":                     "listNotifications",
		"GET /v1/digest":                            "getDigest",
		"POST /v1/threads/{id}/jobs":                "addThreadJob",
		"POST /v1/threads/{id}/comments":            "addThreadComment",
		"GET /v1/threads/{id}/entries":              "listThreadEntries",
		"POST /v1/threads/{id}/presence":            "setThreadPresence",
		"POST /v1/threads/{id}/complete":            "completeThread",
		"POST /v1/threads/{id}/merge":               "mergeThread",
		"GET /v1/jobs/{id}":                         "getJob",
		"GET /v1/jobs/{id}/issue-provenance":        "getJobIssueProvenance",
		"GET /v1/jobs/{id}/provider-recovery":       "getJobProviderRecovery",
		"GET /v1/jobs/{id}/history":                 "getJobHistory",
		"GET /v1/jobs/{id}/events":                  "streamJobEvents",
		"GET /v1/threads/events":                    "streamThreadEvents",
		"POST /v1/worker/attempts/{id}/download":    "recordWorkerDownload",
		"POST /v1/worker/cleanup":                   "workerCleanup",
		"POST /v1/worker/delivery":                  "workerDelivery",
		"POST /v1/jobs/{id}/publish":                "publishJob",
		"POST /v1/jobs/{id}/publication-check":      "checkJobPublication",
		"POST /v1/jobs/{id}/cancel":                 "cancelJob",
		"POST /v1/jobs/{id}/reconcile":              "reconcileJob",
		"POST /v1/jobs/{id}/disposition/failed":     "dispositionJobFailed",
		"POST /v1/jobs/{id}/disposition/canceled":   "dispositionJobCanceled",
		"GET /v1/operations":                        "getOperations",
		"GET /v1/goals":                             "listGoals",
		"POST /v1/goals":                            "createGoal",
		"GET /v1/goals/{id}":                        "getGoal",
		"PUT /v1/goals/{id}":                        "updateGoal",
		"DELETE /v1/goals/{id}":                     "deleteGoal",
		"POST /v1/goals/{id}/plan":                  "planGoal",
		"POST /v1/goals/{id}/plan/send-back":        "sendBackGoalPlan",
		"POST /v1/goals/{id}/proposals/accept":      "acceptGoalProposals",
		"POST /v1/goals/{id}/proposals/dismiss":     "dismissGoalProposals",
		"POST /v1/goals/{id}/proposals/restore":     "restoreGoalProposals",
		"GET /v1/calendar":                          "getCalendar",
		"GET /v1/users/{kind}/{id}/work":            "getUserWork",
		"POST /v1/events":                           "createEvent",
		"GET /v1/events/{id}":                       "getEvent",
		"PUT /v1/events/{id}":                       "updateEvent",
		"DELETE /v1/events/{id}":                    "deleteEvent",
		"PUT /v1/events/{id}/occurrences/{date}":    "replaceEventOccurrence",
		"DELETE /v1/events/{id}/occurrences/{date}": "skipEventOccurrence",
		"PUT /v1/threads/{id}/goal":                 "setThreadGoal",
		"PUT /v1/threads/{id}/working":              "setThreadWorking",
		"PUT /v1/threads/{id}/owner":                "setThreadOwner",
		"PUT /v1/threads/{id}/agent":                "setThreadAgent",
		"PUT /v1/threads/{id}/due-date":             "setThreadDueDate",

		"POST /v1/threads/{id}/criteria":               "addThreadCriterion",
		"PUT /v1/threads/{id}/criteria/{cid}":          "updateThreadCriterion",
		"DELETE /v1/threads/{id}/criteria/{cid}":       "deleteThreadCriterion",
		"PUT /v1/threads/{id}/criteria/{cid}/position": "moveThreadCriterion",

		"PUT /v1/threads/{id}/assets/{asset_id}":    "addThreadAsset",
		"DELETE /v1/threads/{id}/assets/{asset_id}": "removeThreadAsset",
		"PUT /v1/threads/{id}/priority":             "setThreadPriority",
		"PUT /v1/threads/{id}/labels":               "setThreadLabels",
		"PUT /v1/threads/{id}/position":             "moveThread",
		"GET /v1/assets":                            "listAssets",
		"GET /v1/assets/{id}":                       "getAsset",
		"GET /v1/people":                            "listPeople",
		"GET /v1/agents/{name}":                     "getAgent",
		"GET /v1/harness":                           "getHarnessSettings",
		"POST /v1/harness":                          "changeHarnessSettings",
		"GET /v1/compute":                           "listCompute",
		"PATCH /v1/compute/{id}":                    "updateCompute",
		"DELETE /v1/compute/{id}":                   "forgetCompute",
		"GET /v1/projects/access":                   "listProjectAccess",
		"PUT /v1/projects/{alias}/access":           "setProjectAccess",
		"GET /v1/project-groups":                    "listProjectGroups",
		"POST /v1/project-groups":                   "createProjectGroup",
		"PUT /v1/project-groups/{id}":               "updateProjectGroup",
		"DELETE /v1/project-groups/{id}":            "deleteProjectGroup",
		"PUT /v1/project-folders/{alias}":           "setFolderProject",
		"GET /v1/project-groups/{id}/canvas":        "getProjectCanvas",
		"PUT /v1/project-groups/{id}/canvas":        "moveProjectCards",
		"DELETE /v1/project-groups/{id}/canvas":     "clearProjectCanvas",
		"GET /v1/project-folders/{alias}/canvas":    "getFolderCanvas",
		"PUT /v1/project-folders/{alias}/canvas":    "moveFolderCards",
		"DELETE /v1/project-folders/{alias}/canvas": "clearFolderCanvas",
		"GET /v1/templates":                         "listRequestTemplates",
		"POST /v1/templates":                        "createRequestTemplate",
		"GET /v1/templates/{id}":                    "getRequestTemplate",
		"PUT /v1/templates/{id}":                    "updateRequestTemplate",
		"DELETE /v1/templates/{id}":                 "deleteRequestTemplate",
	}
	methods := map[string]struct{}{
		"get": {}, "put": {}, "post": {}, "delete": {}, "options": {},
		"head": {}, "patch": {}, "trace": {},
	}
	got := make(map[string]string)
	for path, rawPathItem := range paths {
		var pathItem map[string]json.RawMessage
		if err := json.Unmarshal(rawPathItem, &pathItem); err != nil || pathItem == nil {
			t.Fatalf("OpenAPI spec %s: path %q must be an object", specPath, path)
		}
		for method, rawOperation := range pathItem {
			if _, isMethod := methods[method]; !isMethod {
				continue
			}
			var operation map[string]json.RawMessage
			if err := json.Unmarshal(rawOperation, &operation); err != nil || operation == nil {
				t.Fatalf("OpenAPI spec %s: %s %s operation must be an object", specPath, strings.ToUpper(method), path)
			}
			var operationID string
			if err := json.Unmarshal(operation["operationId"], &operationID); err != nil || strings.TrimSpace(operationID) == "" {
				t.Fatalf("OpenAPI spec %s: %s %s operation must have a non-empty operationId", specPath, strings.ToUpper(method), path)
			}
			var responses map[string]json.RawMessage
			if err := json.Unmarshal(operation["responses"], &responses); err != nil || len(responses) == 0 {
				t.Errorf("OpenAPI operation %s %s must have a non-empty responses object", strings.ToUpper(method), path)
			} else if _, ok := responses["405"]; !ok {
				t.Errorf("OpenAPI operation %s %s must document a 405 response", strings.ToUpper(method), path)
			}
			key := strings.ToUpper(method) + " " + path
			got[key] = operationID
		}
	}

	var missing, extra []string
	for route, operationID := range want {
		gotID, ok := got[route]
		if !ok {
			missing = append(missing, route)
		} else if gotID != operationID {
			t.Errorf("OpenAPI operation %s has operationId %q, want %q", route, gotID, operationID)
		}
	}
	for route := range got {
		if _, ok := want[route]; !ok {
			extra = append(extra, route)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		t.Errorf("OpenAPI route/method inventory mismatch: missing [%s]; extra [%s]", strings.Join(missing, ", "), strings.Join(extra, ", "))
	}

	seenIDs := make(map[string]string, len(got))
	for route, operationID := range got {
		if prior, exists := seenIDs[operationID]; exists {
			t.Errorf("OpenAPI operationId %q is used by both %s and %s", operationID, prior, route)
		} else {
			seenIDs[operationID] = route
		}
	}
}

func TestScheduleOpenAPIExposesDispatchStateWithoutInternalFields(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "openapi", "rest-api-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	properties := document.Components.Schemas["Schedule"].Properties
	for _, field := range []string{"next_run_at", "pending_occurrence_at", "skipped_occurrences"} {
		if _, ok := properties[field]; !ok {
			t.Errorf("Schedule schema lacks %q", field)
		}
	}
	for _, field := range []string{"next_occurrence_at", "skipped_revision", "skipped_count"} {
		if _, ok := properties[field]; ok {
			t.Errorf("Schedule schema exposes internal field %q", field)
		}
	}
}

func TestScheduleOpenAPICronLengthMatchesServerValidation(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "openapi", "rest-api-v1.json"))
	if err != nil {
		t.Fatalf("read OpenAPI spec: %v", err)
	}
	var document struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]struct {
					MaxLength int `json:"maxLength"`
				} `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI spec: %v", err)
	}
	const expectedCronLimit = 128
	if got := document.Components.Schemas["ScheduleInput"].Properties["cron"].MaxLength; got != expectedCronLimit {
		t.Fatalf("ScheduleInput.cron maxLength=%d; want server limit %d", got, expectedCronLimit)
	}
}

func TestThreadOpenAPIContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "openapi", "rest-api-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	var notice struct {
		Status struct{ Enum []string }
		Count  struct{ Minimum int }
	}
	if err := json.Unmarshal(document.Components.Schemas["ThreadNotification"]["properties"], &notice); err != nil || !slices.Contains(notice.Status.Enum, "comment") || notice.Count.Minimum != 1 {
		t.Fatalf("comment notification schema: %+v %v", notice, err)
	}
	var entry struct {
		Kind            struct{ Enum []string }
		ReplyState      struct{ Enum []string }                     `json:"reply_state"`
		ReplyTo         struct{ Type string }                       `json:"reply_to"`
		RequestedBy     struct{ Type string }                       `json:"requested_by"`
		RequestedByName struct{ Type string }                       `json:"requested_by_name"`
		SkippedReplies  struct{ Items struct{ Required []string } } `json:"skipped_replies"`
		Mentions        struct {
			MaxItems int
			Items    struct {
				Ref string `json:"$ref"`
			}
		}
		DeliveredJobID struct{ Format string } `json:"delivered_job_id"`
		Delivery       struct{ Enum []string }
	}
	if err := json.Unmarshal(document.Components.Schemas["ThreadEntry"]["properties"], &entry); err != nil || entry.DeliveredJobID.Format != "uuid" || !slices.Contains(entry.Delivery.Enum, "delivered") || !slices.Contains(entry.Delivery.Enum, "omitted") {
		t.Fatalf("comment delivery schema: %+v %v", entry, err)
	}
	if !slices.Contains(entry.Kind.Enum, "agent_reply") || !slices.Equal(entry.ReplyState.Enum, []string{"pending", "done", "failed"}) || entry.ReplyTo.Type != "string" || entry.RequestedBy.Type != "string" || entry.RequestedByName.Type != "string" || !slices.Equal(entry.SkippedReplies.Items.Required, []string{"agent", "reason"}) {
		t.Fatalf("agent reply schema: %+v", entry)
	}
	if entry.Mentions.MaxItems != 10 || entry.Mentions.Items.Ref != "#/components/schemas/Mention" {
		t.Fatalf("comment mentions schema: %+v", entry.Mentions)
	}
	var worker struct {
		Comments struct {
			Properties struct{ Notes struct{ MaxItems int } }
		} `json:"ticket_comments"`
	}
	if err := json.Unmarshal(document.Components.Schemas["RemoteWorkerJob"]["properties"], &worker); err != nil || worker.Comments.Properties.Notes.MaxItems != 20 {
		t.Fatalf("worker comment schema: %+v %v", worker, err)
	}
	if document.Info.Version != "1.32.0" {
		t.Fatalf("version=%q want 1.32.0", document.Info.Version)
	}
	if document.Paths["/v1/threads"]["get"] == nil {
		t.Error("OpenAPI missing GET /v1/threads operation")
	}
	for path, method := range map[string]string{"/v1/threads": "post", "/v1/threads/{id}": "get", "/v1/threads/{id}/jobs": "post", "/v1/threads/{id}/complete": "post", "/v1/notifications": "get"} {
		var operation map[string]json.RawMessage
		if raw, ok := document.Paths[path][method]; !ok || json.Unmarshal(raw, &operation) != nil {
			t.Errorf("OpenAPI missing %s %s operation", method, path)
		}
	}
	var threadListOperation struct {
		Description string                       `json:"description"`
		Security    []map[string]json.RawMessage `json:"security"`
	}
	if err := json.Unmarshal(document.Paths["/v1/threads"]["get"], &threadListOperation); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"board order", "opaque cursor", "without task/request text"} {
		if !strings.Contains(threadListOperation.Description, required) {
			t.Errorf("Thread list OpenAPI description must include %q", required)
		}
	}
	if len(threadListOperation.Security) == 0 {
		t.Error("Thread list must require bearer authentication")
	}
	var inboxOperation struct {
		Description string                       `json:"description"`
		Security    []map[string]json.RawMessage `json:"security"`
	}
	if err := json.Unmarshal(document.Paths["/v1/notifications"]["get"], &inboxOperation); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"authenticated recipient", "atomic", "Reads never create notifications", "no read-ack state", "except the author"} {
		if !strings.Contains(inboxOperation.Description, required) {
			t.Errorf("notification OpenAPI description must include %q", required)
		}
	}
	if len(inboxOperation.Security) == 0 {
		t.Error("notification inbox must require bearer authentication")
	}
	var addMemberOperation struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(document.Paths["/v1/threads/{id}/jobs"]["post"], &addMemberOperation); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"a Thread the authenticated principal created or currently owns", "Operators may inspect any Thread but may append only to those they created or own"} {
		if !strings.Contains(addMemberOperation.Description, required) {
			t.Errorf("member-add OpenAPI description must include %q", required)
		}
	}
	var completionOperation struct {
		Description string `json:"description"`
	}
	if err := json.Unmarshal(document.Paths["/v1/threads/{id}/complete"]["post"], &completionOperation); err != nil {
		t.Fatal(err)
	}
	for _, required := range []string{"Bodyless", "independently of its derived aggregate status", "idempotent", "serialize", "anyone else gets the same 404 as a missing ID"} {
		if !strings.Contains(completionOperation.Description, required) {
			t.Errorf("completion OpenAPI description must include %q", required)
		}
	}
	for _, schema := range []string{"ThreadEntry", "ThreadEntryPage", "CommentInput", "CommentResponse", "CreateThreadRequest", "CreateThreadResponse", "AddThreadJobResponse", "ThreadPage", "ThreadSummary", "ThreadSnapshot", "Thread", "ThreadNotification", "ThreadNotificationPage", "ThreadOwnerInput", "ThreadOwnerResponse", "PeopleResponse", "Person"} {
		if document.Components.Schemas[schema] == nil {
			t.Errorf("OpenAPI missing %s schema", schema)
		}
	}
}

func TestIssueProvenanceOpenAPIValidationParity(t *testing.T) {
	specPath := filepath.Join("..", "..", "docs", "openapi", "rest-api-v1.json")
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read OpenAPI spec %s: %v", specPath, err)
	}
	var document struct {
		Components struct {
			Schemas map[string]map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode OpenAPI spec: %v", err)
	}
	provenance := document.Components.Schemas["IssueProvenance"]
	if provenance == nil {
		t.Fatal("OpenAPI spec is missing IssueProvenance schema")
	}
	var properties map[string]map[string]json.RawMessage
	if err := json.Unmarshal(provenance["properties"], &properties); err != nil {
		t.Fatalf("decode IssueProvenance properties: %v", err)
	}

	t.Run("title UTF-8 byte bound", func(t *testing.T) {
		title := properties["title"]
		var maxLength, maxBytes int
		var description string
		if err := json.Unmarshal(title["maxLength"], &maxLength); err != nil || maxLength != 4096 {
			t.Fatalf("title maxLength = %d, %v; want 4096 characters", maxLength, err)
		}
		if err := json.Unmarshal(title["x-maxBytes"], &maxBytes); err != nil || maxBytes != 4096 {
			t.Fatalf("title x-maxBytes = %d, %v; want 4096 bytes", maxBytes, err)
		}
		if err := json.Unmarshal(title["description"], &description); err != nil || !strings.Contains(description, "UTF-8 byte length") || !strings.Contains(description, "maxLength counts characters") {
			t.Fatalf("title description %q must distinguish UTF-8 byte length from character-count maxLength", description)
		}

		handler := newTestHandler(t, newTestManager(t, managerConfig(4, 4, 8)), nil)
		handler.config.MaxRequestBodyBytes = 8192
		requestBody := func(value string) string {
			body, err := json.Marshal(map[string]any{
				"repository": "widget",
				"task":       "bounded title test",
				"issue":      42,
				"issue_provenance": map[string]any{
					"tracker": "github", "source_repository": "acme/widget", "issue_number": 42,
					"version": strings.Repeat("a", 64), "url": "https://github.com/acme/widget/issues/42", "title": value,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			return string(body)
		}
		if response := postJob(handler, requestBody(strings.Repeat("é", 2048)), "title-at-byte-limit"); response.Code != 202 {
			t.Fatalf("2048 two-byte characters (4096 UTF-8 bytes) status=%d, body=%s; want accepted", response.Code, response.Body.String())
		}
		assertError(t, postJob(handler, requestBody(strings.Repeat("é", 2049)), "title-over-byte-limit"), 400, "invalid_request")
	})

	t.Run("source repository excludes dot components", func(t *testing.T) {
		var pattern string
		if err := json.Unmarshal(properties["source_repository"]["pattern"], &pattern); err != nil {
			t.Fatalf("decode source_repository pattern: %v", err)
		}
		compiled, err := regexp.Compile(pattern)
		if err != nil {
			t.Fatalf("compile source_repository pattern: %v", err)
		}
		for _, repository := range []string{"acme/widget", "owner/-repo", "owner/.hidden", "owner/..."} {
			if !compiled.MatchString(repository) {
				t.Errorf("source_repository pattern rejects valid server repository %q", repository)
			}
		}
		for _, repository := range []string{"owner/.", "owner/..", "owner/../repo", "owner/repo/extra"} {
			if compiled.MatchString(repository) {
				t.Errorf("source_repository pattern accepts invalid server repository %q", repository)
			}
		}
	})
}

func TestOpenAPIRoleDependentListingContract(t *testing.T) {
	specPath := filepath.Join("..", "..", "docs", "openapi", "rest-api-v1.json")
	data, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Info struct {
			Version string `json:"version"`
		} `json:"info"`
		Paths map[string]struct {
			Get struct {
				Description string                       `json:"description"`
				Security    []map[string]json.RawMessage `json:"security"`
				Parameters  []struct {
					Name string `json:"name"`
					In   string `json:"in"`
				} `json:"parameters"`
				Responses map[string]struct {
					Description string `json:"description"`
					Content     map[string]struct {
						Schema struct {
							Ref   string `json:"$ref"`
							OneOf []struct {
								Ref string `json:"$ref"`
							} `json:"oneOf"`
						} `json:"schema"`
					} `json:"content"`
				} `json:"responses"`
			} `json:"get"`
			Post struct {
				Description string `json:"description"`
			} `json:"post"`
		} `json:"paths"`
		Components struct {
			Schemas map[string]struct {
				Required             []string                   `json:"required"`
				Properties           map[string]json.RawMessage `json:"properties"`
				AdditionalProperties *bool                      `json:"additionalProperties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	if document.Info.Version != "1.32.0" {
		t.Errorf("OpenAPI version = %q, want 1.32.0", document.Info.Version)
	}
	workerSessions := document.Paths["/v1/worker-sessions"].Get
	if !strings.Contains(workerSessions.Description, "Heartbeat is advisory") || !strings.Contains(workerSessions.Description, "boot ID") || !strings.Contains(workerSessions.Description, "active and retired") {
		t.Errorf("worker-session listing OpenAPI description omits its redaction or advisory contract: %s", workerSessions.Description)
	}
	if len(workerSessions.Parameters) != 3 {
		t.Errorf("worker-session list parameters=%+v; want limit and composite cursor fields", workerSessions.Parameters)
	}
	if len(workerSessions.Security) == 0 {
		t.Error("worker-session list must require bearer authentication")
	}
	workerPageSchema := document.Components.Schemas["WorkerSessionPage"]
	for _, field := range []string{"next_created_at", "next_id"} {
		if _, ok := workerPageSchema.Properties[field]; !ok {
			t.Errorf("worker session page schema omits %q", field)
		}
	}
	for _, route := range []string{"/v1/schedules", "/v1/schedules/{id}", "/v1/schedules/{id}/history", "/v1/schedules/{id}/runs", "/v1/schedules/{id}/run"} {
		if _, ok := document.Paths[route]; !ok {
			t.Errorf("OpenAPI spec is missing %s", route)
		}
	}
	for name, description := range map[string]string{"list": document.Paths["/v1/schedules"].Get.Description, "create": document.Paths["/v1/schedules"].Post.Description} {
		for _, phrase := range []string{"named operator", "legacy shared"} {
			if !strings.Contains(description, phrase) {
				t.Errorf("schedule %s OpenAPI description omits %q: %s", name, phrase, description)
			}
		}
	}
	if !strings.Contains(document.Paths["/v1/schedules"].Post.Description, "principal ID as schedule owner") || !strings.Contains(document.Paths["/v1/schedules"].Post.Description, "scoped to the caller's principal") {
		t.Errorf("schedule create OpenAPI description omits owner or idempotency identity: %s", document.Paths["/v1/schedules"].Post.Description)
	}
	for _, name := range []string{"ScheduleInput", "Schedule", "ScheduleList", "ScheduleMutation", "ScheduleAuditEvent", "ScheduleHistory", "ScheduleRun", "ScheduleRunPage", "WorkerSessionPage", "WorkerSessionSummary"} {
		if _, ok := document.Components.Schemas[name]; !ok {
			t.Errorf("OpenAPI spec is missing %s schema", name)
		}
	}
	scheduleHistory := document.Paths["/v1/schedules/{id}/history"].Get
	if !strings.Contains(scheduleHistory.Description, "history starts empty") || !strings.Contains(scheduleHistory.Description, "after_revision") {
		t.Errorf("schedule history description omits legacy-history or pagination contract: %s", scheduleHistory.Description)
	}
	if len(scheduleHistory.Parameters) != 3 {
		t.Errorf("schedule history parameters=%+v; want schedule ID, limit, and after_revision", scheduleHistory.Parameters)
	}
	for _, status := range []string{"200", "400", "401", "404", "405", "500", "503"} {
		if _, exists := scheduleHistory.Responses[status]; !exists {
			t.Errorf("schedule history route is missing documented HTTP %s response", status)
		}
	}
	runsRoute := document.Paths["/v1/schedules/{id}/runs"].Get
	if !strings.Contains(runsRoute.Description, "task text") || !strings.Contains(runsRoute.Description, "retained") || len(runsRoute.Parameters) != 3 {
		t.Errorf("schedule runs route omits retention, privacy, or pagination contract: %+v", runsRoute)
	}
	provenanceRoute, ok := document.Paths["/v1/jobs/{id}/issue-provenance"]
	if !ok {
		t.Fatal("OpenAPI spec is missing GET /v1/jobs/{id}/issue-provenance")
	}
	provenance200, ok := provenanceRoute.Get.Responses["200"]
	if !ok {
		t.Fatal("provenance route is missing its 200 response")
	}
	provenanceSchema := provenance200.Content["application/json"].Schema.Ref
	if provenanceSchema != "#/components/schemas/JobIssueProvenance" {
		t.Errorf("provenance response schema = %q", provenanceSchema)
	}
	if provenanceRoute.Get.Description == "" {
		t.Error("provenance route is missing its behavior and authorization description")
	}
	for _, status := range []string{"401", "404", "405", "500", "503"} {
		if _, exists := provenanceRoute.Get.Responses[status]; !exists {
			t.Errorf("provenance route is missing documented HTTP %s response", status)
		}
	}
	listing, ok := document.Paths["/v1/jobs"]
	if !ok {
		t.Fatal("OpenAPI spec is missing GET /v1/jobs")
	}
	queryNames := map[string]bool{}
	for _, parameter := range listing.Get.Parameters {
		if parameter.In == "query" {
			queryNames[parameter.Name] = true
		}
	}
	for _, parameter := range []string{"limit", "after", "snapshot", "cursor"} {
		if !queryNames[parameter] {
			t.Errorf("GET /v1/jobs is missing query parameter %q", parameter)
		}
	}
	response := listing.Get.Responses["200"].Content["application/json"].Schema
	refs := map[string]bool{}
	for _, alternative := range response.OneOf {
		refs[alternative.Ref] = true
	}
	if !refs["#/components/schemas/JobPage"] || !refs["#/components/schemas/SubmitterJobPage"] {
		t.Errorf("GET /v1/jobs response oneOf refs = %v", refs)
	}
	for name, required := range map[string][]string{
		"SubmitterJobPage":   {"jobs", "has_more", "next_cursor"},
		"JobSnapshot":        {"submitted_by"},
		"JobIssueProvenance": {"job_id", "issue_provenance"},
	} {
		schema, exists := document.Components.Schemas[name]
		if !exists {
			t.Errorf("missing %s schema", name)
			continue
		}
		for _, field := range required {
			if !containsString(schema.Required, field) {
				t.Errorf("%s required fields %v omit %q", name, schema.Required, field)
			}
			if _, exists := schema.Properties[field]; !exists {
				t.Errorf("%s properties omit %q", name, field)
			}
		}
		if name == "JobIssueProvenance" && (schema.AdditionalProperties == nil || *schema.AdditionalProperties) {
			t.Error("JobIssueProvenance must reject fields outside the provenance projection")
		}
	}
	for _, expected := range []string{"submitter", "operator", "15 minutes", "restart", "process memory"} {
		if !strings.Contains(listing.Get.Description, expected) {
			t.Errorf("listing description omits %q", expected)
		}
	}
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
