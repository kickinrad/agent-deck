package web

import (
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// GET /api/personas lists the persona folders under ~/.personas so the
// create-session dialog can offer each one as a preset (its name as the
// title, its folder as the working directory). Every non-hidden directory
// is a persona; files and dot-entries are skipped. A missing folder means
// no personas.

// PersonasResponse is the /api/personas body.
type PersonasResponse struct {
	Personas []Persona `json:"personas"`
}

// Persona is one persona folder.
type Persona struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

// personasDir returns the folder that holds the personas; tests swap it.
var personasDir = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".personas"), nil
}

func init() {
	registerFeatureRoutes(func(s *Server, mux *http.ServeMux) {
		mux.HandleFunc("/api/personas", s.handlePersonas)
	})
}

func (s *Server) handlePersonas(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeAPIError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
		return
	}
	if !s.authorizeRequest(r) {
		writeAPIError(w, http.StatusUnauthorized, "UNAUTHORIZED", "unauthorized")
		return
	}
	dir, err := personasDir()
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, ErrCodeInternalError, "failed to locate the personas folder")
		return
	}
	personas, err := listPersonas(dir)
	if err != nil {
		writeAPIError(w, http.StatusInternalServerError, ErrCodeInternalError, "failed to read the personas folder")
		return
	}
	writeJSON(w, http.StatusOK, PersonasResponse{Personas: personas})
}

// listPersonas returns the non-hidden directories in dir, sorted by name.
func listPersonas(dir string) ([]Persona, error) {
	out := []Persona{}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		out = append(out, Persona{Name: e.Name(), Path: filepath.Join(dir, e.Name())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
