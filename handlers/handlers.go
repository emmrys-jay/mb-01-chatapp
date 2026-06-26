package handlers

import (
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"sync"

	"github.com/emmrys-jay/mb-bootcamp-scaffold/ai"
)

var tmpl = template.Must(template.ParseFiles("templates/index.html"))

// In-memory conversation history shared across all requests.
var (
	mu      sync.Mutex
	history []ai.Message
)

func Index(w http.ResponseWriter, r *http.Request) {
	if err := tmpl.Execute(w, nil); err != nil {
		log.Printf("template error: %v", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

// Chat is the SSE streaming endpoint.
//
// How it works, end to end:
//
//  1. Browser POSTs the current user message as JSON {"message": "..."}
//  2. Handler appends it to the server-side history, then calls ai.ChatStream
//     with the full history so the model has context from previous turns
//  3. Each token is flushed to the browser as an SSE event
//  4. When the stream ends the full assistant reply is appended to history
func Chat(w http.ResponseWriter, r *http.Request) {
	// - 1. Read the current user message ───────────────────────────────────
	var req struct {
		Message string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Message == "" {
		http.Error(w, "message is required", http.StatusBadRequest)
		return
	}

	// - 2. Append user message to history ──────────────────────────────────
	mu.Lock()
	history = append(history, ai.Message{Role: "user", Content: req.Message})
	snapshot := make([]ai.Message, len(history))
	copy(snapshot, history)
	mu.Unlock()

	// - 3. Set SSE headers ─────────────────────────────────────────────────
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported by this server", http.StatusInternalServerError)
		return
	}

	// - 4. Build messages: system prompt + full history ────────────────────
	messages := append([]ai.Message{
		{Role: "system", Content: "You are a helpful and concise assistant. Answer clearly and directly."},
	}, snapshot...)

	// - 5. Stream tokens to the browser, accumulate the full reply ─────────
	var fullReply string
	err := ai.ChatStream(ai.DefaultModel, messages, func(chunk string) error {
		fullReply += chunk
		encoded, _ := json.Marshal(chunk)
		fmt.Fprintf(w, "data: %s\n\n", encoded)
		flusher.Flush()
		return nil
	})

	if err != nil {
		log.Printf("stream error: %v", err)
		fmt.Fprintf(w, "data: %s\n\n", `"[Error: AI stream interrupted]"`)
		flusher.Flush()
		return
	}

	// - 6. Save assistant reply to history, then signal completion ─────────
	mu.Lock()
	history = append(history, ai.Message{Role: "assistant", Content: fullReply})
	mu.Unlock()

	fmt.Fprintf(w, "data: \"[DONE]\"\n\n")
	flusher.Flush()
}

// History returns the full conversation history as JSON.
func History(w http.ResponseWriter, r *http.Request) {
	mu.Lock()
	snapshot := make([]ai.Message, len(history))
	copy(snapshot, history)
	mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(snapshot)
}
