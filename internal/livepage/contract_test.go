package livepage

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const fixtureDir = "../../docs/roadmap/live-editing-fixtures"

// frame is an SSE event as the fixtures write it: the event type, the optional SSE id and the data.
type frame struct {
	Event string          `json:"event"`
	ID    string          `json:"id,omitempty"`
	Data  json.RawMessage `json:"data"`
}

// emojiExample pins UTF-16 offsets: request.changes applied to base_text gives expected_text.
type emojiExample struct {
	BaseText     string       `json:"base_text"`
	Request      StepsRequest `json:"request"`
	ExpectedText string       `json:"expected_text"`
}

// suggestionsExample pins what an agent's result becomes: the change from base_text to result_text
// as suggestions on base_text. The browser specs draw the same ones.
type suggestionsExample struct {
	BaseText    string `json:"base_text"`
	ResultText  string `json:"result_text"`
	Suggestions []struct {
		From   int    `json:"from"`
		To     int    `json:"to"`
		Insert string `json:"insert"`
	} `json:"suggestions"`
}

// fixtureTypes maps every fixture file (by name prefix) to the type it must decode into.
// Event fixtures are listed by their event type in eventTypes.
var fixtureTypes = map[string]func() any{
	"request-steps.json":                func() any { return &StepsRequest{} },
	"response-steps.json":               func() any { return &StepsResponse{} },
	"request-presence.json":             func() any { return &PresenceRequest{} },
	"response-open.json":                func() any { return &Snapshot{} },
	"request-suggestion-decision.json":  func() any { return &SuggestionDecisionRequest{} },
	"request-suggestions-batch.json":    func() any { return &SuggestionBatchRequest{} },
	"response-suggestion-decision.json": func() any { return &SuggestionDecisionResponse{} },
	"request-comment.json":              func() any { return &CommentRequest{} },
	"request-comment-reply.json":        func() any { return &CommentReplyRequest{} },
	"response-comment.json":             func() any { return &PageComment{} },
	"request-save.json":                 func() any { return &SaveRequest{} },
	"response-save.json":                func() any { return &SaveResponse{} },
	"request-delegation-selection.json": func() any { return &DelegationRequest{} },
	"request-delegation-section.json":   func() any { return &DelegationRequest{} },
	"request-delegation-card.json":      func() any { return &DelegationRequest{} },
	"request-delegation-send-back.json": func() any { return &DelegationRequest{} },
	"response-delegation.json":          func() any { return &Delegation{} },
	"example-emoji-step.json":           func() any { return &emojiExample{} },
	"example-suggestions.json":          func() any { return &suggestionsExample{} },
}

var eventTypes = map[string]func() any{
	EventSteps:             func() any { return &StepsEvent{} },
	EventPresence:          func() any { return &PresenceEvent{} },
	EventParticipantJoin:   func() any { return &ParticipantJoinEvent{} },
	EventParticipantLeave:  func() any { return &ParticipantLeaveEvent{} },
	EventSuggestionCreate:  func() any { return &SuggestionEvent{} },
	EventSuggestionUpdate:  func() any { return &SuggestionEvent{} },
	EventSuggestionResolve: func() any { return &SuggestionEvent{} },
	EventComment:           func() any { return &CommentEvent{} },
	EventCommentRemoved:    func() any { return &CommentRemovedEvent{} },
	EventSaved:             func() any { return &SavedEvent{} },
	EventDelegationStatus:  func() any { return &DelegationEvent{} },
	EventDelegationDone:    func() any { return &DelegationEvent{} },
	EventResync:            func() any { return &ResyncEvent{} },
	EventError:             func() any { return &ErrorEvent{} },
	EventPing:              func() any { return &PingEvent{} },
}

// durableEvents carry an SSE id of {epoch}:{seq}; the others never do.
var durableEvents = []string{EventSteps, EventSuggestionCreate, EventSuggestionUpdate, EventSuggestionResolve, EventComment, EventCommentRemoved, EventSaved, EventDelegationStatus, EventDelegationDone}

// errorCodes lists every error code in the contract's table that has a JSON body.
var errorCodes = []string{
	"invalid_request", "invalid_changes", "unauthorized", "read_only", "not_found", "stale_rev", "epoch_changed",
	"resync_required", "idempotency_conflict", "suggestion_outdated", "suggestion_resolved", "target_changed",
	"delegation_finished", "page_live", "step_too_large", "page_too_large", "rate_limited", "not_supported",
	"stream_capacity", "notebook_unavailable", "notebook_timeout", "forbidden", "comment_limit",
}

func TestFixturesDecodeStrictly(t *testing.T) {
	names, err := filepath.Glob(filepath.Join(fixtureDir, "*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no fixtures found: %v", err)
	}
	seenEvents := map[string]bool{}
	seenCodes := map[string]bool{}
	seenFiles := map[string]bool{}
	for _, path := range names {
		name := filepath.Base(path)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(name, func(t *testing.T) {
			switch {
			case strings.HasPrefix(name, "event-"):
				var f frame
				decodeStrict(t, data, &f)
				checkRequired(t, data, reflect.TypeFor[frame](), "")
				build, ok := eventTypes[f.Event]
				if !ok {
					t.Fatalf("unknown event type %q", f.Event)
				}
				seenEvents[f.Event] = true
				durable := slices.Contains(durableEvents, f.Event)
				if durable != (f.ID != "") {
					t.Fatalf("event %q: id %q, want an id only on durable events", f.Event, f.ID)
				}
				target := build()
				decodeStrict(t, f.Data, target)
				checkRequired(t, f.Data, reflect.TypeOf(target).Elem(), "data")
			case strings.HasPrefix(name, "error-"):
				var response ErrorResponse
				decodeStrict(t, data, &response)
				checkRequired(t, data, reflect.TypeFor[ErrorResponse](), "")
				want := strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(name, "error-"), ".json"), "-", "_")
				if response.Error.Code != want {
					t.Fatalf("code %q, want %q from the file name", response.Error.Code, want)
				}
				if response.Error.Message == "" {
					t.Fatal("message is empty")
				}
				seenCodes[want] = true
				if want == "stale_rev" && (response.Epoch == "" || response.Rev == nil || len(response.Steps) == 0) {
					t.Fatal("stale_rev needs epoch, rev and steps")
				}
				if (want == "epoch_changed" || want == "resync_required") && (response.Epoch == "" || response.Rev == nil) {
					t.Fatalf("%s needs epoch and rev", want)
				}
			default:
				build, ok := fixtureTypes[name]
				if !ok {
					t.Fatalf("fixture %s has no type in fixtureTypes", name)
				}
				seenFiles[name] = true
				target := build()
				decodeStrict(t, data, target)
				checkRequired(t, data, reflect.TypeOf(target).Elem(), "")
				if request, ok := target.(*DelegationRequest); ok {
					checkDelegationRequest(t, *request)
				}
			}
		})
	}
	for event := range eventTypes {
		if !seenEvents[event] {
			t.Errorf("no fixture for event %q", event)
		}
	}
	for _, code := range errorCodes {
		if !seenCodes[code] {
			t.Errorf("no fixture for error %q", code)
		}
	}
	for name := range fixtureTypes {
		if !seenFiles[name] {
			t.Errorf("fixture %s is listed but missing", name)
		}
	}
}

func checkDelegationRequest(t *testing.T, request DelegationRequest) {
	t.Helper()
	target := request.Target
	switch target.Kind {
	case TargetSelection:
		if target.From == nil || target.To == nil || target.Rev == nil || target.Quote == "" || request.Page == "" {
			t.Fatal("a selection needs page, from, to, rev and quote")
		}
	case TargetSection:
		if len(target.HeadingPath) == 0 || request.Page == "" {
			t.Fatal("a section needs page and heading_path")
		}
	case TargetCard:
		if target.CardID == "" || request.Page != "" {
			t.Fatal("a card needs card_id and no page")
		}
	default:
		t.Fatalf("unknown target kind %q", target.Kind)
	}
	if request.Result != ResultSuggestions && request.Result != ResultPR {
		t.Fatalf("unknown result %q", request.Result)
	}
}

func decodeStrict(t *testing.T, data []byte, target any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		t.Fatalf("decode into %T: %v", target, err)
	}
}

var unmarshalerType = reflect.TypeFor[json.Unmarshaler]()

// checkRequired fails when a field whose json tag has no omitempty is missing from data,
// at any depth. A required pointer field may be null.
func checkRequired(t *testing.T, data json.RawMessage, typ reflect.Type, path string) {
	t.Helper()
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) || reflect.PointerTo(typ).Implements(unmarshalerType) {
		return
	}
	switch typ.Kind() {
	case reflect.Slice:
		var items []json.RawMessage
		if err := json.Unmarshal(data, &items); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for i, item := range items {
			checkRequired(t, item, typ.Elem(), path+"["+strconv.Itoa(i)+"]")
		}
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for i := range typ.NumField() {
			field := typ.Field(i)
			name, options, _ := strings.Cut(field.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue
			}
			value, present := fields[name]
			if !present {
				if !strings.Contains(options, "omitempty") {
					t.Errorf("%s.%s is required", path, name)
				}
				continue
			}
			checkRequired(t, value, field.Type, path+"."+name)
		}
	}
}

func TestEmojiStepUsesUTF16Offsets(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(fixtureDir, "example-emoji-step.json"))
	if err != nil {
		t.Fatal(err)
	}
	var example emojiExample
	decodeStrict(t, data, &example)
	got, err := example.Request.Changes.Apply(example.BaseText)
	if err != nil {
		t.Fatal(err)
	}
	if got != example.ExpectedText {
		t.Fatalf("applied text %q, want %q", got, example.ExpectedText)
	}
}

func TestChangeSetRoundTripsCodeMirrorJSON(t *testing.T) {
	const wire = `[3,[4,"Thé ☕"],7,[2,"🎉",""],[0],4]`
	var changes ChangeSet
	if err := json.Unmarshal([]byte(wire), &changes); err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(changes)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != wire {
		t.Fatalf("round trip %s, want %s", out, wire)
	}
}

func TestApplyRefusesChangesThatDoNotFit(t *testing.T) {
	for name, test := range map[string]struct{ text, changes string }{
		"too short":            {"abc", `[2]`},
		"too long":             {"abc", `[2,[2]]`},
		"splits an emoji":      {"a😀b", `[2,[0,"x"],2]`},
		"negative length":      {"abc", `[-1,4]`},
		"line is not a string": {"abc", `[[0,1],3]`},
		"empty section":        {"abc", `[[],3]`},
		"not an array":         {"abc", `{"retain":3}`},
	} {
		t.Run(name, func(t *testing.T) {
			var changes ChangeSet
			err := json.Unmarshal([]byte(test.changes), &changes)
			if err == nil {
				_, err = changes.Apply(test.text)
			}
			if !errors.Is(err, ErrInvalidChanges) {
				t.Fatalf("error %v, want ErrInvalidChanges", err)
			}
		})
	}
}

func TestApplyCountsAstralCharactersAsTwoUnits(t *testing.T) {
	var changes ChangeSet
	if err := json.Unmarshal([]byte(`[2,[1,"!"]]`), &changes); err != nil {
		t.Fatal(err)
	}
	got, err := changes.Apply("😀?")
	if err != nil {
		t.Fatal(err)
	}
	if got != "😀!" {
		t.Fatalf("got %q, want %q", got, "😀!")
	}
}
