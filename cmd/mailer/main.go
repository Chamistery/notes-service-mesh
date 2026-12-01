package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"

	"notes/internal/notes"
)

func env(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}

func main() {
	notesURL, err := url.Parse(env("NOTES_URL", "http://127.0.0.1:18081"))
	if err != nil || notesURL.Host == "" || (notesURL.Scheme != "http" && notesURL.Scheme != "https") {
		log.Fatal("NOTES_URL must be an absolute HTTP(S) URL")
	}
	sender, err := loadSMTP()
	if err != nil {
		log.Fatal(err)
	}
	client := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	server := &http.Server{
		Addr:              env("MAILER_ADDR", "127.0.0.1:8080"),
		Handler:           routes(notesURL, client, sender.send),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      25 * time.Second,
		IdleTimeout:       time.Minute,
	}
	log.Printf("mailer listening on %s", server.Addr)
	log.Fatal(server.ListenAndServe())
}

func routes(base *url.URL, client *http.Client, send func(context.Context, notes.Note) error) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("POST /notes/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, err := strconv.ParseUint(id, 10, 64); err != nil {
			http.Error(w, "note not found", http.StatusNotFound)
			return
		}
		note, err := fetchNote(r.Context(), client, base, id)
		if err != nil {
			log.Printf("fetch note %s: %v", id, err)
			http.Error(w, "notes service unavailable", http.StatusBadGateway)
			return
		}
		if note == nil {
			http.Error(w, "note not found", http.StatusNotFound)
			return
		}
		if err := send(r.Context(), *note); err != nil {
			log.Printf("send note %s: %v", id, err)
			http.Error(w, "mail delivery failed", http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

func fetchNote(ctx context.Context, client *http.Client, base *url.URL, id string) (*notes.Note, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base.JoinPath("notes", id).String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, nil
	case http.StatusOK:
		var note notes.Note
		if err := json.NewDecoder(resp.Body).Decode(&note); err != nil {
			return nil, err
		}
		if note.ID != id {
			return nil, errors.New("unexpected note ID in response")
		}
		return &note, nil
	default:
		return nil, fmt.Errorf("upstream returned %s", resp.Status)
	}
}
