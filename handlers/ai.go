package handlers

import (
	"log"
	"net/http"
	"strings"

	"github.com/EOEboh/mb-project-05-writing-assistant/ai"
)

// aiResultData is passed to the "ai-result" template fragment.
type aiResultData struct {
	Command string // display label for the command that was run
	Result  string // AI-generated replacement text
	Error   string // non-empty on failure
}

// AICommand handles POST /ai/command.
//
// ── What is new in Project 05 ─────────────────────────────────────────────────
//
// Previous projects ran AI on a full document (resume, article, code snippet).
// Here the AI operates on a selection of text chosen by the user at runtime.
// The command determines the system prompt; the selected text is the user message.
//
// The result is returned as an HTML fragment. JavaScript reads from a hidden
// textarea in the fragment and replaces the selection in the editor. This keeps
// the "apply" action in JavaScript (where selection state lives) while the AI
// call and rendering stay in Go.
//
// Available commands and their intent:
//
//	summarize : distil selected text to 2–3 sentences
//	expand    : elaborate with more detail and examples
//	fix       : correct grammar, spelling, and clarity
//	rephrase  : rewrite for flow without changing the meaning
//
// ─────────────────────────────────────────────────────────────────────────────
func (h *Handler) AICommand(w http.ResponseWriter, r *http.Request) {
	command := strings.TrimSpace(r.FormValue("command"))
	text := strings.TrimSpace(r.FormValue("text"))

	// ── 1. Validate input ─────────────────────────────────────────────────
	if text == "" {
		renderFragment(w, "ai-result", aiResultData{
			Command: displayName(command),
			Error:   "No text selected. Highlight text in the editor before running a command.",
		})
		return
	}

	if len([]rune(text)) > 4000 {
		renderFragment(w, "ai-result", aiResultData{
			Command: displayName(command),
			Error:   "Selection is too long. Select up to 4,000 characters.",
		})
		return
	}

	prompt, ok := commandPrompt(command)
	if !ok {
		renderFragment(w, "ai-result", aiResultData{
			Command: displayName(command),
			Error:   "Unknown command: " + command,
		})
		return
	}

	// ── 2. Call ai.Chat() ─────────────────────────────────────────────────
	// Each AI command is a focused single-call task — the selected text is
	// the user message and the command defines the system behaviour.
	// ai.Chat() (non-streaming) is appropriate because partial text
	// replacements would be confusing.
	result, err := ai.Chat(ai.DefaultModel, []ai.Message{
		{Role: "system", Content: prompt},
		{Role: "user", Content: text},
	})
	if err != nil {
		log.Printf("ai command %q: %v", command, err)
		renderFragment(w, "ai-result", aiResultData{
			Command: displayName(command),
			Error:   "AI request failed: " + err.Error(),
		})
		return
	}

	// ── 3. Return the result fragment ─────────────────────────────────────
	renderFragment(w, "ai-result", aiResultData{
		Command: displayName(command),
		Result:  strings.TrimSpace(result),
	})
}

// ── Prompts ───────────────────────────────────────────────────────────────────

// commandPrompt returns the system prompt for the given command key.
// All prompts end with "Return only the result" - critical for the apply-to-editor
// flow. Any preamble ("Here is your summary:") would be inserted into the
// document, which is incorrect behaviour.
func commandPrompt(command string) (string, bool) {
	prompts := map[string]string{
		"summarize": `You are an expert writing assistant. Summarize the provided text in 2 to 3 concise sentences that capture the key ideas.

Return only the summary. No preamble, no explanation, no "Here is a summary:" prefix.`,

		"expand": `You are an expert writing assistant. Expand the provided text with more detail, concrete examples, and depth. Match the existing tone and style.

Return only the expanded text. No preamble, no explanation, no "Here is the expanded version:" prefix.`,

		"fix": `You are an expert copy editor. Fix any grammar, spelling, punctuation, and clarity issues in the provided text. Preserve the original meaning, structure, and voice.

Return only the corrected text. Do not add explanations, notes, or change tracking.`,

		"rephrase": `You are an expert writing assistant. Rephrase the provided text to improve sentence flow, word choice, and readability. Preserve the original meaning and approximate length.

Return only the rephrased text. No preamble, no explanation.`,
	}

	p, ok := prompts[command]
	return p, ok
}

// displayName maps command keys to human-readable labels for the UI.
func displayName(command string) string {
	names := map[string]string{
		"summarize": "Summarize",
		"expand":    "Expand",
		"fix":       "Fix Grammar",
		"rephrase":  "Rephrase",
	}
	if n, ok := names[command]; ok {
		return n
	}
	return command
}
