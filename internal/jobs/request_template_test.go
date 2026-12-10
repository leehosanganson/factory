package restjobs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const requestTemplateTestTaskBytes = 256

func requestTemplateTestConfig() Config {
	config := testConfig()
	config.MaxTaskBytes = requestTemplateTestTaskBytes
	return config
}

func requestTemplateInput(name string) RequestTemplateInput {
	return RequestTemplateInput{Repository: "widget", Name: name, Task: "Update the opening hours on the contact page", Agent: ""}
}

// runRequestTemplateContract holds every store backend to the same rules.
func runRequestTemplateContract(t *testing.T, store RequestTemplateStore) {
	t.Helper()
	created, err := store.CreateRequestTemplate("alice", RequestTemplateInput{Repository: "widget", Name: "Opening hours", Task: "Update the opening hours", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Repository != "widget" || created.Name != "Opening hours" || created.Task != "Update the opening hours" || created.Agent != "codex" || created.CreatedBy != "alice" || created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("created template = %+v", created)
	}
	automatic, err := store.CreateRequestTemplate("bob", requestTemplateInput("Hours, automatic"))
	if err != nil || automatic.Agent != "" {
		t.Fatalf("automatic template = %+v err=%v, want empty agent", automatic, err)
	}
	other, err := store.CreateRequestTemplate("alice", RequestTemplateInput{Repository: "gadget", Name: "Other project", Task: "Other"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := store.GetRequestTemplate(created.ID)
	if err != nil || got.ID != created.ID || got.Name != created.Name || got.Agent != "codex" {
		t.Fatalf("get template = %+v err=%v", got, err)
	}
	if _, err := store.GetRequestTemplate("tpl_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing template error = %v, want ErrNotFound", err)
	}

	widget, err := store.ListRequestTemplates("widget")
	if err != nil || len(widget) != 2 || widget[0].ID != created.ID || widget[1].ID != automatic.ID {
		t.Fatalf("widget templates = %+v err=%v, want creation order", widget, err)
	}
	all, err := store.ListRequestTemplates("")
	if err != nil || len(all) != 3 || all[2].ID != other.ID {
		t.Fatalf("all templates = %+v err=%v", all, err)
	}
	if none, err := store.ListRequestTemplates("unknown"); err != nil || len(none) != 0 {
		t.Fatalf("unknown project templates = %+v err=%v, want empty", none, err)
	}

	for name, input := range map[string]RequestTemplateInput{
		"blank name":      {Repository: "widget", Name: "  ", Task: "task"},
		"name too long":   {Repository: "widget", Name: strings.Repeat("n", 81), Task: "task"},
		"control in name": {Repository: "widget", Name: "bad\nname", Task: "task"},
		"blank task":      {Repository: "widget", Name: "name", Task: "   "},
		"task too large":  {Repository: "widget", Name: "name", Task: strings.Repeat("t", requestTemplateTestTaskBytes+1)},
		"blank project":   {Repository: " ", Name: "name", Task: "task"},
		"invalid agent":   {Repository: "widget", Name: "name", Task: "task", Agent: "bad agent!"},
	} {
		if _, err := store.CreateRequestTemplate("alice", input); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: create error = %v, want ErrInvalidInput", name, err)
		}
	}
	if _, err := store.CreateRequestTemplate(legacySharedPrincipalID, requestTemplateInput("shared")); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("legacy shared creator error = %v, want ErrInvalidInput", err)
	}
	// Eighty characters is allowed even when it takes more than eighty bytes.
	if _, err := store.CreateRequestTemplate("alice", requestTemplateInput(strings.Repeat("é", 80))); err != nil {
		t.Fatalf("80-character name error = %v", err)
	}

	// A teammate may read and use a template but may not change it.
	if err := store.DeleteRequestTemplate(created.ID, "bob", false); !errors.Is(err, ErrRequestTemplateForbidden) {
		t.Fatalf("teammate delete error = %v, want ErrRequestTemplateForbidden", err)
	}
	if _, err := store.UpdateRequestTemplate(created.ID, "bob", false, RequestTemplateInput{Repository: "widget", Name: "Taken", Task: "Taken"}); !errors.Is(err, ErrRequestTemplateForbidden) {
		t.Fatalf("teammate update error = %v, want ErrRequestTemplateForbidden", err)
	}
	if unchanged, _ := store.GetRequestTemplate(created.ID); unchanged.Name != "Opening hours" {
		t.Fatalf("forbidden update changed the template: %+v", unchanged)
	}

	// The creator may edit, and the project cannot change.
	updated, err := store.UpdateRequestTemplate(created.ID, "alice", false, RequestTemplateInput{Repository: "widget", Name: "Hours", Task: "New hours", Agent: ""})
	if err != nil || updated.Name != "Hours" || updated.Task != "New hours" || updated.Agent != "" || updated.CreatedBy != "alice" || updated.UpdatedAt.Before(created.UpdatedAt) {
		t.Fatalf("creator update = %+v err=%v", updated, err)
	}
	if _, err := store.UpdateRequestTemplate(created.ID, "alice", false, RequestTemplateInput{Repository: "gadget", Name: "Hours", Task: "New hours"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("project change error = %v, want ErrInvalidInput", err)
	}
	if _, err := store.UpdateRequestTemplate("tpl_missing", "alice", false, requestTemplateInput("x")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing update error = %v, want ErrNotFound", err)
	}

	// An operator may change any template.
	if _, err := store.UpdateRequestTemplate(automatic.ID, "operator", true, RequestTemplateInput{Repository: "widget", Name: "Operator edit", Task: "Operator task"}); err != nil {
		t.Fatalf("operator update error = %v", err)
	}
	if err := store.DeleteRequestTemplate(other.ID, "operator", true); err != nil {
		t.Fatalf("operator delete error = %v", err)
	}
	if _, err := store.GetRequestTemplate(other.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted template read error = %v, want ErrNotFound", err)
	}
	if err := store.DeleteRequestTemplate(other.ID, "operator", true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete error = %v, want ErrNotFound", err)
	}
	if err := store.DeleteRequestTemplate(created.ID, "alice", false); err != nil {
		t.Fatalf("creator delete error = %v", err)
	}
	remaining, err := store.ListRequestTemplates("")
	if err != nil || len(remaining) != 2 {
		t.Fatalf("remaining templates = %+v err=%v, want two", remaining, err)
	}
}

func TestRequestTemplateContractMemory(t *testing.T) {
	manager, err := NewManager(requestTemplateTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runRequestTemplateContract(t, manager)
}

func TestRequestTemplateContractSQLite(t *testing.T) {
	store, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "request-templates.db"), requestTemplateTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runRequestTemplateContract(t, store)
}

func runRequestTemplateLimit(t *testing.T, store RequestTemplateStore) {
	t.Helper()
	for i := 0; i < MaxRequestTemplates; i++ {
		if _, err := store.CreateRequestTemplate("alice", requestTemplateInput("n")); err != nil {
			t.Fatalf("template %d: %v", i, err)
		}
	}
	if _, err := store.CreateRequestTemplate("alice", requestTemplateInput("one too many")); !errors.Is(err, ErrRequestTemplateLimit) {
		t.Fatalf("limit error = %v, want ErrRequestTemplateLimit", err)
	}
}

func TestRequestTemplateLimitMemory(t *testing.T) {
	manager, err := NewManager(requestTemplateTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()
	runRequestTemplateLimit(t, manager)
}

func TestRequestTemplateLimitSQLite(t *testing.T) {
	store, err := OpenSQLiteServerStore(filepath.Join(privateSQLiteDir(t), "request-template-limit.db"), requestTemplateTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runRequestTemplateLimit(t, store)
}

func TestPostgresRequestTemplateContract(t *testing.T) {
	dsn := os.Getenv("FACTORY_TEST_POSTGRES_URL")
	if dsn == "" {
		if os.Getenv("FACTORY_REQUIRE_POSTGRES_TEST") == "1" {
			t.Fatal("FACTORY_REQUIRE_POSTGRES_TEST=1 but FACTORY_TEST_POSTGRES_URL is unset")
		}
		t.Skip("set FACTORY_TEST_POSTGRES_URL to run PostgreSQL request template coverage")
	}
	admin, err := sqlOpenPGX(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	store, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), requestTemplateTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer store.CloseStore()
	runRequestTemplateContract(t, store)
	// The limit counts every saved request, so it gets a fresh database of its own.
	limitStore, err := NewPostgresStore(scopedPostgresDB(t, admin, dsn), requestTemplateTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer limitStore.CloseStore()
	runRequestTemplateLimit(t, limitStore)
}
