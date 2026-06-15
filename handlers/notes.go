package handlers

import (
	"database/sql"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/EOEboh/mb-project-05-writing-assistant/db"
)

// tmpl is parsed once at startup.
// The FuncMap registers formatTime so templates can render relative timestamps.
var tmpl = template.Must(
	template.New("base").
		Funcs(template.FuncMap{
			"formatTime": formatTime,
		}).
		ParseFiles("templates/index.html"),
)

// ── Handler struct ────────────────────────────────────────────────────────────

// Handler holds the shared dependencies for all HTTP handlers.
//
// Using a struct instead of package-level variables (the approach in P01–P04)
// makes dependencies explicit and keeps handlers testable — you can inject a
// test database without modifying any package-level state.
type Handler struct {
	db *db.DB
}

// New constructs a Handler with the given database connection.
// Call this once in main and register the returned handler's methods as routes.
func New(d *db.DB) *Handler {
	return &Handler{db: d}
}

// ── Template data types ───────────────────────────────────────────────────────

// indexData carries data for the full "index" template.
type indexData struct {
	Notes []db.Note
}

// noteListData carries the list of notes for the "note-list" fragment.
type noteListData struct {
	Notes    []db.Note
	ActiveID int64 // highlights the currently open note in the sidebar
}

// saveStatus is returned to HTMX after every auto-save.
type saveStatus struct {
	Error     string
	UpdatedAt time.Time
}

// ── Handlers ──────────────────────────────────────────────────────────────────

// Index serves the full writing assistant page.
// The sidebar note list is loaded separately by HTMX on "load".
func (h *Handler) Index(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if err := tmpl.ExecuteTemplate(w, "index", nil); err != nil {
		log.Printf("index template: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

// ListNotes returns the "note-list" HTML fragment.
// Called by HTMX on page load and after any create/delete operation.
func (h *Handler) ListNotes(w http.ResponseWriter, r *http.Request) {
	notes, err := h.db.ListNotes()
	if err != nil {
		log.Printf("list notes: %v", err)
		renderFragment(w, "note-list", noteListData{})
		return
	}
	renderFragment(w, "note-list", noteListData{Notes: notes})
}

// CreateNote creates a blank note and returns the editor fragment.
//
// The HX-Trigger response header fires a custom "noteListChanged" event.
// The sidebar listens for this event and refreshes automatically — no
// JavaScript required. This is the HTMX server-event pattern.
func (h *Handler) CreateNote(w http.ResponseWriter, r *http.Request) {
	id, err := h.db.CreateNote()
	if err != nil {
		log.Printf("create note: %v", err)
		http.Error(w, "could not create note", http.StatusInternalServerError)
		return
	}

	note, err := h.db.GetNote(id)
	if err != nil {
		log.Printf("get created note %d: %v", id, err)
		http.Error(w, "could not load new note", http.StatusInternalServerError)
		return
	}

	// Fire the server event — the sidebar's hx-trigger listens for this.
	w.Header().Set("HX-Trigger", "noteListChanged")
	w.Header().Set("HX-Push-Url", fmt.Sprintf("/notes/%d", id))
	renderFragment(w, "editor", note)
}

// GetNote returns the editor fragment for an existing note.
// Direct browser requests (no HX-Request header) are redirected to /
// so the app always starts from the index page.
func (h *Handler) GetNote(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("HX-Request") == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}

	id, err := pathID(r)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	note, err := h.db.GetNote(id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "note not found", http.StatusNotFound)
		return
	}
	if err != nil {
		log.Printf("get note %d: %v", id, err)
		http.Error(w, "could not load note", http.StatusInternalServerError)
		return
	}

	w.Header().Set("HX-Push-Url", fmt.Sprintf("/notes/%d", id))
	renderFragment(w, "editor", note)
}

// UpdateNote is the auto-save handler.
//
// ── New in Project 05 ─────────────────────────────────────────────────────────
//
// HTMX triggers this PUT every time the user pauses typing for 1.5 seconds
// (configured with hx-trigger="keyup changed delay:1500ms").
// The "changed" modifier ensures HTMX only fires if the value actually changed;
// the "delay:" modifier debounces rapid keystrokes into a single request.
//
// Returning HX-Trigger: noteListChanged refreshes the sidebar without a
// page reload — the note title updates in the list when the user renames a note.
// ─────────────────────────────────────────────────────────────────────────────
func (h *Handler) UpdateNote(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		renderFragment(w, "save-status", saveStatus{Error: "invalid note ID"})
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	content := r.FormValue("content")

	// Auto-title: if the title is empty or still "Untitled", derive it from
	// the first non-empty line of the content. This mirrors how Notion
	// automatically titles documents from their first heading.
	title = autoTitle(title, content)

	if err := h.db.UpdateNote(id, title, content); err != nil {
		log.Printf("update note %d: %v", id, err)
		renderFragment(w, "save-status", saveStatus{Error: "save failed"})
		return
	}

	// Trigger a sidebar refresh so the title updates in the note list.
	w.Header().Set("HX-Trigger", "noteListChanged")
	renderFragment(w, "save-status", saveStatus{UpdatedAt: time.Now()})
}

// DeleteNote removes a note and signals the sidebar to refresh.
// Returns an empty 200 response; HTMX removes the element via hx-swap="delete".
func (h *Handler) DeleteNote(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		http.Error(w, "invalid note id", http.StatusBadRequest)
		return
	}

	if err := h.db.DeleteNote(id); err != nil {
		log.Printf("delete note %d: %v", id, err)
		http.Error(w, "could not delete note", http.StatusInternalServerError)
		return
	}

	// Refresh the sidebar and render the empty editor state.
	// The delete button in the editor targets #editor with hx-swap="innerHTML",
	// so returning the empty-editor fragment here clears the editor area.
	w.Header().Set("HX-Trigger", "noteListChanged")
	renderFragment(w, "empty-editor", nil)
}

// ── Private helpers ───────────────────────────────────────────────────────────

// renderFragment writes a named template as a text/html HTMX fragment.
func renderFragment(w http.ResponseWriter, name string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := tmpl.ExecuteTemplate(w, name, data); err != nil {
		log.Printf("render fragment %q: %v", name, err)
	}
}

// pathID extracts the {id} path parameter and parses it as int64.
func pathID(r *http.Request) (int64, error) {
	raw := r.PathValue("id")
	if raw == "" {
		return 0, fmt.Errorf("missing id")
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid id %q: %w", raw, err)
	}
	return id, nil
}

// autoTitle derives a title from the first non-empty line of content when
// the explicit title is empty or still the default "Untitled".
func autoTitle(title, content string) string {
	if title != "" && !strings.EqualFold(title, "untitled") {
		return title
	}
	for _, line := range strings.Split(content, "\n") {
		// Strip common Markdown heading prefixes so "# Hello" becomes "Hello"
		line = strings.TrimLeft(strings.TrimSpace(line), "#")
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len([]rune(line)) > 60 {
			runes := []rune(line)
			return string(runes[:60]) + "..."
		}
		return line
	}
	if title == "" {
		return "Untitled"
	}
	return title
}

// formatTime returns a human-readable relative timestamp for template use.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	diff := time.Since(t)
	switch {
	case diff < time.Minute:
		return "just now"
	case diff < time.Hour:
		return fmt.Sprintf("%d min ago", int(diff.Minutes()))
	case diff < 24*time.Hour:
		return fmt.Sprintf("%d hr ago", int(diff.Hours()))
	case diff < 7*24*time.Hour:
		return fmt.Sprintf("%d days ago", int(diff.Hours()/24))
	default:
		return t.Format("Jan 2, 2006")
	}
}
