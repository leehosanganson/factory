package agentmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
)

// Factory is Factory as one person's connected agent meets it.
type Factory struct {
	// Call sends one request to the Factory API as the agent. body is nil or is sent as JSON. revision is 0, or is sent as
	// If-Match for a change that the API guards that way.
	Call func(ctx context.Context, method, path string, query url.Values, body any, revision int64) (status int, answer []byte)
	// Folders lists the folders the person may open.
	Folders func() ([]string, error)
	// Ticket finds the ticket with this asset ID when the agent may put an asset on it. Otherwise status is that of the
	// refusal and link is nil. link puts an asset on the ticket, by its asset ID.
	Ticket func(ctx context.Context, id string) (link func(ctx context.Context, assetID string) error, status int)
	// Agents lists the agents that can be given a ticket.
	Agents []Agent
	// Person is the person's id, and Admin says that they are an admin.
	Person string
	Admin  bool
	Memory func(ctx context.Context, repository, project, query, id string) (string, error)
	// Remember keeps a decision. Without kept, text says why it was not kept.
	Remember func(ctx context.Context, repository, project, title, text, replaces string) (answer string, kept bool, err error)
	// MemoryOnly leaves only the tools of project memory, remember among them, also when ReadOnly is set.
	MemoryOnly bool
	// ReadOnly and OneProject are the limits the person gave the agent. The API keeps to them by itself.
	ReadOnly   bool
	OneProject bool
	// Address is where people open Factory, such as https://factory.example/ui.
	Address string
}

// Agent is one that Factory runs, as opposed to the connected agent that calls the tools.
type Agent struct {
	Name  string `json:"name"`
	Label string `json:"label,omitempty"`
	Ready bool   `json:"ready"`
}

// toolError is a refusal that the agent reads and can act on.
type toolError struct {
	status  int
	code    string
	message string
}

func (e *toolError) Error() string { return e.message }

func refuse(format string, args ...any) error {
	return &toolError{message: fmt.Sprintf(format, args...)}
}

func hasStatus(err error, status int) bool {
	var refusal *toolError
	return errors.As(err, &refusal) && refusal.status == status
}

func hasCode(err error, code string) bool {
	var refusal *toolError
	return errors.As(err, &refusal) && refusal.code == code
}

// MCP defaults to a destructive write. The write hints do not apply to reads.
type annotations struct {
	ReadOnly    bool  `json:"readOnlyHint,omitempty"`
	Destructive *bool `json:"destructiveHint,omitempty"`
	Idempotent  bool  `json:"idempotentHint,omitempty"`
	OpenWorld   bool  `json:"openWorldHint"`
}

var (
	reads   = annotations{ReadOnly: true}
	adds    = annotations{Destructive: new(false)}
	changes = annotations{Idempotent: true}
	ends    = annotations{}
)

type tool struct {
	Name        string         `json:"name"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations annotations    `json:"annotations"`

	run func(ctx context.Context, factory Factory, arguments json.RawMessage) (any, error)
}

// define makes a tool from the function that runs it. The fields of A are its arguments: the json tag names one,
// desc describes it, enum lists its values, and omitempty makes it optional.
func define[A any](name, title, description string, hints annotations, run func(context.Context, Factory, A) (any, error)) tool {
	return tool{
		Name: name, Title: title, Description: description, Annotations: hints, InputSchema: schemaOf(reflect.TypeFor[A]()),
		run: func(ctx context.Context, factory Factory, raw json.RawMessage) (any, error) {
			var arguments A
			if err := decodeArguments(raw, &arguments); err != nil {
				return nil, err
			}
			return run(ctx, factory, arguments)
		},
	}
}

func schemaOf(arguments reflect.Type) map[string]any {
	properties, required := map[string]any{}, []string{}
	for i := range arguments.NumField() {
		field := arguments.Field(i)
		name, option, _ := strings.Cut(field.Tag.Get("json"), ",")
		property := map[string]any{"description": field.Tag.Get("desc")}
		kind := field.Type
		if kind.Kind() == reflect.Pointer {
			kind = kind.Elem()
		}
		switch kind.Kind() {
		case reflect.Slice:
			property["type"], property["items"] = "array", map[string]any{"type": "string"}
		case reflect.Bool:
			property["type"] = "boolean"
		case reflect.Int:
			property["type"] = "integer"
		default:
			property["type"] = "string"
		}
		if values := field.Tag.Get("enum"); values != "" {
			property["enum"] = strings.Split(values, ",")
		}
		properties[name] = property
		if option != "omitempty" {
			required = append(required, name)
		}
	}
	schema := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func decodeArguments(raw json.RawMessage, into any) error {
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{}`)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil || decoder.Decode(new(struct{})) != io.EOF {
		var wrong *json.UnmarshalTypeError
		if errors.As(err, &wrong) && wrong.Field != "" {
			return refuse("The argument %q has the wrong type.", wrong.Field)
		}
		return refuse("The arguments are not valid: %v", err)
	}
	value := reflect.ValueOf(into).Elem()
	for i := range value.NumField() {
		name, option, _ := strings.Cut(value.Type().Field(i).Tag.Get("json"), ",")
		if option != "omitempty" && value.Field(i).IsZero() {
			return refuse("The argument %q is needed.", name)
		}
	}
	return nil
}

func (t tool) call(ctx context.Context, factory Factory, arguments json.RawMessage) (text string, failed bool) {
	answer, err := t.run(ctx, factory, arguments)
	if err != nil {
		return err.Error(), true
	}
	if text, ok := answer.(memoryText); ok {
		return string(text), false
	}
	return string(encode(answer)), false
}

// get, send and act are the three ways a tool uses the API: read, change with a body, and change without one.
func get(ctx context.Context, factory Factory, path string, query url.Values, into any) error {
	return factory.request(ctx, http.MethodGet, path, query, nil, into)
}

func send(ctx context.Context, factory Factory, method, path string, body map[string]any, into any) error {
	return factory.request(ctx, method, path, nil, body, into)
}

func act(ctx context.Context, factory Factory, path string) error {
	return factory.request(ctx, http.MethodPost, path, nil, nil, nil)
}

func (f Factory) request(ctx context.Context, method, path string, query url.Values, body map[string]any, into any) error {
	return f.requestAt(ctx, method, path, query, body, 0, into)
}

// requestAt is request for a change that starts from a revision.
func (f Factory) requestAt(ctx context.Context, method, path string, query url.Values, body map[string]any, revision int64, into any) error {
	var sent any
	if body != nil {
		sent = body
	}
	status, answer := f.Call(ctx, method, path, query, sent, revision)
	if status < 200 || status > 299 {
		return refusal(status, answer)
	}
	if into == nil {
		return nil
	}
	if err := json.Unmarshal(answer, into); err != nil {
		return refuse("Factory gave an answer that could not be read. Try again.")
	}
	return nil
}

// ticketFor finds the ticket that a new asset is for. It is called before the asset is made. Without an ID there is none.
func (f Factory) ticketFor(ctx context.Context, id string) (func(ctx context.Context, assetID string) error, error) {
	if id == "" {
		return nil, nil
	}
	link, status := f.Ticket(ctx, id)
	if link == nil && status != http.StatusNotFound {
		return nil, refuse("Factory cannot read the ticket right now. Try again.")
	}
	if link == nil {
		return nil, refusal(status, nil)
	}
	return link, nil
}

// notLinked is what an answer says of an asset that was made and is not on its ticket.
const notLinked = "ticket: it was made, but Factory could not put it on the ticket."

func refusal(status int, answer []byte) error {
	var body struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(answer, &body)
	message := body.Error.Message
	switch {
	case status == http.StatusNotFound:
		message = "Not found. It does not exist, or the person you act for cannot see it."
	case message == "" || message == "Request is invalid.":
		message = fmt.Sprintf("Factory refused this (%d). Check the ids and the values.", status)
	}
	return &toolError{status: status, code: body.Error.Code, message: message}
}

// segment is one part of an API path that is an id or a folder's name. These never need escaping, so anything that does
// is not one.
func segment(what, value string) (string, error) {
	if value == "." || value == ".." || strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.')
	}) >= 0 || value == "" {
		return "", refuse("%q is not %s.", shorten(value, 80), what)
	}
	return value, nil
}

// shorten cuts text to at most limit characters.
func shorten(text string, limit int) string {
	count := 0
	for at := range text {
		if count == limit {
			return text[:at] + "…"
		}
		count++
	}
	return text
}

func (f Factory) link(parts ...string) string {
	escaped := make([]string, len(parts))
	for i, part := range parts {
		escaped[i] = url.PathEscape(part)
	}
	return f.Address + "#" + strings.Join(escaped, "/")
}
