package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func rotateServer(t *testing.T, next string) (*httptest.Server, *string) {
	t.Helper()
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/account/tokens/rotate" {
			http.Error(w, `{"error":"unexpected"}`, http.StatusTeapot)
			return
		}
		auth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"token":"` + next + `","meta":{"name":"laptop"}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &auth
}

// A token from ~/.hz_config is replaced in the file, not printed: the next
// hz command just works, and the new secret never lands in scrollback. Other
// keys survive, and the file stays private.
func TestTokenRotateWritesTheConfigItCameFrom(t *testing.T) {
	const old, next = apiTokenPrefix + "old", apiTokenPrefix + "new"
	srv, auth := rotateServer(t, next)
	path := filepath.Join(t.TempDir(), "hz_config")
	if err := os.WriteFile(path, []byte(`{"host":"`+srv.URL+`","token":"`+old+`","note":"keep"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HZ_CONFIG", path)
	t.Setenv("HZ_TOKEN", "")

	c := newClient("", "")
	var err error
	stdout := captureStdout(t, func() { err = dispatch(c, "token", []string{"rotate"}) })
	if err != nil {
		t.Fatal(err)
	}
	if *auth != "Bearer "+old {
		t.Errorf("rotate sent %q, want the old token as bearer", *auth)
	}
	if strings.Contains(stdout, next) {
		t.Error("the new token was printed although it was written to the config")
	}
	b, _ := os.ReadFile(path)
	var doc map[string]string
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc["token"] != next || doc["note"] != "keep" || doc["host"] != srv.URL {
		t.Errorf("config after rotate = %v", doc)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("config mode %v, want 0600", st.Mode().Perm())
	}
}

// A token from HZ_TOKEN is not in any file hz may rewrite: print it, and
// leave a config holding some other token alone.
func TestTokenRotateFromTheEnvironmentPrints(t *testing.T) {
	const old, next = apiTokenPrefix + "old", apiTokenPrefix + "new"
	srv, _ := rotateServer(t, next)
	path := filepath.Join(t.TempDir(), "hz_config")
	orig := `{"host":"` + srv.URL + `","token":"` + apiTokenPrefix + `other"}`
	_ = os.WriteFile(path, []byte(orig), 0o600)
	t.Setenv("HZ_CONFIG", path)
	t.Setenv("HZ_TOKEN", old)

	c := newClient("", "")
	var err error
	stdout := captureStdout(t, func() { err = dispatch(c, "token", []string{"rotate"}) })
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(stdout) != next {
		t.Errorf("stdout = %q, want the new token alone", stdout)
	}
	if b, _ := os.ReadFile(path); string(b) != orig {
		t.Errorf("config was rewritten: %s", b)
	}
}
