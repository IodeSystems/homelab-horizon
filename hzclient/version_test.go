package hzclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// versionTestServer is a minimal in-memory version store that drives the
// version endpoint's real wire shape: POST returns {"slot","version"}, GET
// returns {"next","current"}. It is deliberately not the full hz server — the
// shapes test in internal/server pins the full contract against the real
// handler.
type versionTestServer struct {
	next    string
	current string
	// lastRequest records the last POST body so tests can assert what was sent.
	lastRequest string
}

func (v *versionTestServer) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "POST /api/deploy/version":
			var req struct {
				Slot    string `json:"slot"`
				Version string `json:"version"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			v.lastRequest = req.Slot + "\x00" + req.Version
			if req.Slot != "next" && req.Slot != "current" {
				http.Error(w, "slot must be next or current", http.StatusBadRequest)
				return
			}
			if req.Version == "" {
				http.Error(w, "version must be non-empty", http.StatusBadRequest)
				return
			}
			if len(req.Version) > 128 {
				http.Error(w, "version too long", http.StatusBadRequest)
				return
			}
			if strings.ContainsAny(req.Version, " \t\n\r") {
				http.Error(w, "version must not contain whitespace", http.StatusBadRequest)
				return
			}
			if req.Slot == "next" {
				v.next = req.Version
			} else {
				v.current = req.Version
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"slot": req.Slot, "version": req.Version})

		case "GET /api/deploy/version":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"next": v.next, "current": v.current})

		default:
			http.NotFound(w, r)
		}
	}
}

func TestRecordVersionThenGetVersionsRoundTrip(t *testing.T) {
	store := &versionTestServer{}
	c, _ := newTestClient(t, store.handler(t))

	if err := c.RecordVersion(context.Background(), SlotNext, "v1.2.3"); err != nil {
		t.Fatal("RecordVersion(next, v1.2.3):", err)
	}
	if err := c.RecordVersion(context.Background(), SlotCurrent, "v1.2.4"); err != nil {
		t.Fatal("RecordVersion(current, v1.2.4):", err)
	}

	next, current, err := c.GetVersions(context.Background())
	if err != nil {
		t.Fatal("GetVersions:", err)
	}
	if next != "v1.2.3" {
		t.Errorf("next = %q, want v1.2.3", next)
	}
	if current != "v1.2.4" {
		t.Errorf("current = %q, want v1.2.4", current)
	}
}

func TestGetVersionsWithNothingRecorded(t *testing.T) {
	store := &versionTestServer{}
	c, _ := newTestClient(t, store.handler(t))

	next, current, err := c.GetVersions(context.Background())
	if err != nil {
		t.Fatal("GetVersions:", err)
	}
	if next != "" {
		t.Errorf("next = %q, want empty", next)
	}
	if current != "" {
		t.Errorf("current = %q, want empty", current)
	}
}

func TestRecordVersionBadSlot(t *testing.T) {
	store := &versionTestServer{}
	c, _ := newTestClient(t, store.handler(t))

	err := c.RecordVersion(context.Background(), SlotName("bogus"), "v1.0.0")
	if err == nil {
		t.Fatal("RecordVersion with slot 'bogus' was accepted")
	}
	if !strings.Contains(err.Error(), "not a slot") {
		t.Errorf("error = %q, want it to say 'not a slot'", err.Error())
	}
}

func TestRecordVersionEmptyVersion(t *testing.T) {
	store := &versionTestServer{}
	c, _ := newTestClient(t, store.handler(t))

	err := c.RecordVersion(context.Background(), SlotNext, "")
	if err == nil {
		t.Fatal("RecordVersion with empty version was accepted")
	}
	if !strings.Contains(err.Error(), "non-empty") {
		t.Errorf("error = %q, want it to say 'non-empty'", err.Error())
	}
}

func TestRecordVersionWhitespaceVersion(t *testing.T) {
	store := &versionTestServer{}
	c, _ := newTestClient(t, store.handler(t))

	for _, v := range []string{"v1.0 0", "v1\t0", "v1\n0", "v1\r0"} {
		err := c.RecordVersion(context.Background(), SlotNext, v)
		if err == nil {
			t.Errorf("RecordVersion accepted whitespace version %q", v)
		}
	}
}

func TestRecordVersionTooLong(t *testing.T) {
	store := &versionTestServer{}
	c, _ := newTestClient(t, store.handler(t))

	long := strings.Repeat("a", 129)
	err := c.RecordVersion(context.Background(), SlotNext, long)
	if err == nil {
		t.Fatal("RecordVersion accepted a 129-char version")
	}
	if !strings.Contains(err.Error(), "128") {
		t.Errorf("error = %q, want it to mention 128", err.Error())
	}
}

func TestRecordVersionServer400(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "slot must be next or current", http.StatusBadRequest)
	})
	err := c.RecordVersion(context.Background(), SlotNext, "v1.0.0")
	if err == nil {
		t.Fatal("RecordVersion returned nil on server 400")
	}
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusBadRequest {
		t.Errorf("error = %v, want *StatusError with code 400", err)
	}
}

func TestRecordVersionServer500(t *testing.T) {
	c, _ := newTestClient(t, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "failed to save config", http.StatusInternalServerError)
	})
	err := c.RecordVersion(context.Background(), SlotNext, "v1.0.0")
	if err == nil {
		t.Fatal("RecordVersion returned nil on server 500")
	}
	var se *StatusError
	if !errors.As(err, &se) || se.Code != http.StatusInternalServerError {
		t.Errorf("error = %v, want *StatusError with code 500", err)
	}
}

func TestGetVersionsTransportFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	srv.Close() // nothing is listening now
	c, err := New(Options{BaseURL: srv.URL, Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.GetVersions(context.Background())
	if !errors.Is(err, ErrTransport) {
		t.Fatalf("GetVersions on a closed server: got %v, want ErrTransport", err)
	}
}

// TestGetVersionsDecodesServerShapedBody pins the wire shape by decoding the
// exact body the server's handler writes (map[string]string{"next","current"}).
// The server writes a map, not a struct, so there is no server type to mirror
// structurally; the test decodes a literal body to prove the client's two
// fields arrive.
func TestGetVersionsDecodesServerShapedBody(t *testing.T) {
	body := `{"next":"v1.2.3","current":"v4.5.6"}`
	c, _ := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/deploy/version" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	})
	next, current, err := c.GetVersions(context.Background())
	if err != nil {
		t.Fatal("GetVersions:", err)
	}
	if next != "v1.2.3" {
		t.Errorf("next = %q, want v1.2.3", next)
	}
	if current != "v4.5.6" {
		t.Errorf("current = %q, want v4.5.6", current)
	}
}

// TestRecordVersionSendsCorrectBody asserts the POST body the client sends
// matches what the server expects.
func TestRecordVersionSendsCorrectBody(t *testing.T) {
	store := &versionTestServer{}
	c, _ := newTestClient(t, store.handler(t))

	if err := c.RecordVersion(context.Background(), SlotCurrent, "abc-123"); err != nil {
		t.Fatal(err)
	}
	// lastRequest is "slot\x00version"
	want := "current\x00abc-123"
	if store.lastRequest != want {
		t.Errorf("server received %q, want %q", store.lastRequest, want)
	}
}
