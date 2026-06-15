package main

import (
	"log"
	"net/http"
	"os"

	"github.com/EOEboh/mb-project-05-writing-assistant/db"
	"github.com/EOEboh/mb-project-05-writing-assistant/handlers"
)

func main() {
	// Open (or create) the SQLite database.
	// The file is created on first run; subsequent runs reuse it.
	dbPath := envOr("DB_PATH", "notes.db")
	store, err := db.Open(dbPath)
	if err != nil {
		log.Fatalf("database: %v", err)
	}
	defer store.Close()
	log.Printf("database: %s opened", dbPath)

	// Build handler with injected database dependency.
	// Using a struct instead of package-level state keeps handlers testable.
	h := handlers.New(store)

	mux := http.NewServeMux()

	// Static files
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir("static"))))

	// Routes
	//   GET  /              → writing assistant main page
	//   GET  /notes         → note list fragment (HTMX sidebar)
	//   POST /notes         → create new note, return editor fragment
	//   GET  /notes/{id}    → note editor fragment (HTMX content area)
	//   PUT  /notes/{id}    → auto-save note, return save-status fragment
	//   DELETE /notes/{id}  → delete note, trigger sidebar refresh
	//   POST /ai/command    → run AI command on selected text, return result fragment
	mux.HandleFunc("/", h.Index)
	mux.HandleFunc("GET /notes", h.ListNotes)
	mux.HandleFunc("POST /notes", h.CreateNote)
	mux.HandleFunc("GET /notes/{id}", h.GetNote)
	mux.HandleFunc("PUT /notes/{id}", h.UpdateNote)
	mux.HandleFunc("DELETE /notes/{id}", h.DeleteNote)
	mux.HandleFunc("POST /ai/command", h.AICommand)

	addr := ":" + envOr("PORT", "8080")
	log.Printf("Writing Assistant running → http://localhost%s", addr)
	log.Fatal(http.ListenAndServe(addr, mux))
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
