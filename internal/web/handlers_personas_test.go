package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func usePersonasDir(t *testing.T, dir string) {
	t.Helper()
	orig := personasDir
	personasDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { personasDir = orig })
}

func getPersonas(t *testing.T) PersonasResponse {
	t.Helper()
	w := httptest.NewRecorder()
	(&Server{}).handlePersonas(w, httptest.NewRequest(http.MethodGet, "/api/personas", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", w.Code, w.Body.String())
	}
	var got PersonasResponse
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestHandlePersonas_ListsSortedPersonaFolders(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"piper", "bob", ".claude", ".worktrees"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	usePersonasDir(t, dir)

	got := getPersonas(t).Personas
	want := []Persona{{Name: "bob", Path: filepath.Join(dir, "bob")}, {Name: "piper", Path: filepath.Join(dir, "piper")}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("personas = %+v, want %+v", got, want)
	}
}

func TestHandlePersonas_MissingFolderIsEmpty(t *testing.T) {
	usePersonasDir(t, filepath.Join(t.TempDir(), "absent"))
	if got := getPersonas(t).Personas; got == nil || len(got) != 0 {
		t.Errorf("personas = %#v, want an empty list", got)
	}
}

func TestHandlePersonas_RequiresGETAndAuth(t *testing.T) {
	srv := &Server{cfg: Config{Token: "secret"}}
	w := httptest.NewRecorder()
	srv.handlePersonas(w, httptest.NewRequest(http.MethodPost, "/api/personas", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", w.Code)
	}
	w = httptest.NewRecorder()
	srv.handlePersonas(w, httptest.NewRequest(http.MethodGet, "/api/personas", nil))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated status = %d, want 401", w.Code)
	}
}
