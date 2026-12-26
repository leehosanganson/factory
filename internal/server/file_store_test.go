package restserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileStoreConfig(t *testing.T) {
	const base = `{"mode":"local_process","repositories":{"widget":"/srv/widget"},"harness":{"executable":"pi","args":["-p","{system_prompt}","{task}"]},"api_key_file":"/run/secrets/api-key","file_store":`
	for _, bad := range []string{`null`, `{}`, `{"kind":"other"}`, `{"kind":"folder","path":"relative"}`, `{"kind":"folder","path":"/x","allow_http":false}`, `{"kind":"folder","path":"/x","unknown":true}`, `{"kind":"s3"}`} {
		if _, err := LoadConfig(writeConfig(t, base+bad+"}")); err == nil || !strings.Contains(err.Error(), "file_store") {
			t.Fatalf("%s: %v", bad, err)
		}
	}
	dir := t.TempDir()
	c, err := LoadConfig(writeConfig(t, base+`{"kind":"folder","path":"`+dir+`"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"files", "files-temporary", "downloads"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = c.OpenFileStore(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"files", "files-temporary", "downloads"} {
		_, err := os.Stat(filepath.Join(dir, name))
		if os.IsNotExist(err) != (name == "files-temporary") {
			t.Fatalf("unexpected removal: %s", name)
		}
	}
	key := filepath.Join(dir, "test-key")
	if err := os.WriteFile(key, []byte("fake-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c.FileStore = &FileStoreConfig{Kind: "s3", Endpoint: "http://garage", Bucket: "test", Region: "garage", AccessKeyIDFile: key, SecretAccessKeyFile: key}
	c.Persistence.Backend = PersistenceBackendSQLite
	if _, err := c.OpenFileStore(); err == nil {
		t.Fatal("insecure endpoint accepted")
	}
	c.FileStore.AllowHTTP = true
	if _, err := c.OpenFileStore(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, []byte("fake-token\nsecond"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.OpenFileStore(); err == nil || !strings.Contains(err.Error(), "file_store.access_key_id_file") || strings.Contains(err.Error(), "fake-token") {
		t.Fatal("unsafe secret error")
	}
}
