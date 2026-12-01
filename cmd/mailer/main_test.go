package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strings"
	"testing"

	"notes/internal/notes"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestSendNote(t *testing.T) {
	const valid = `{"id":"1","title":"Идея","content":"Текст"}`
	for _, tt := range []struct {
		name   string
		status int
		json   string
		smtp   error
		want   int
		send   bool
	}{
		{"delivered", 200, valid, nil, 204, true},
		{"missing", 404, "", nil, 404, false},
		{"upstream down", 503, "", nil, 502, false},
		{"invalid JSON", 200, "{", nil, 502, false},
		{"wrong note", 200, `{"id":"2"}`, nil, 502, false},
		{"SMTP rejected", 200, valid, errors.New("rejected"), 502, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			base, _ := url.Parse("http://127.0.0.1:18081")
			client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" || r.URL.String() != base.String()+"/notes/1" || r.Header.Get("Accept") != "application/json" {
					t.Fatalf("unexpected notes request: %s %s %v", r.Method, r.URL, r.Header)
				}
				return &http.Response{StatusCode: tt.status, Body: io.NopCloser(strings.NewReader(tt.json))}, nil
			})}
			calls := 0
			handler := routes(base, client, func(_ context.Context, n notes.Note) error {
				calls++
				if n.ID != "1" || n.Title != "Идея" || n.Content != "Текст" {
					t.Fatalf("unexpected note: %+v", n)
				}
				return tt.smtp
			})
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, httptest.NewRequest("POST", "/notes/1/send", nil))
			if resp.Code != tt.want || calls > 1 || (calls == 1) != tt.send {
				t.Errorf("status %d, attempted deliveries %d", resp.Code, calls)
			}
		})
	}
}

func TestMessage(t *testing.T) {
	s := &smtpSender{from: &mail.Address{Address: "notes@example.test"}, to: &mail.Address{Address: "student@example.test"}}
	note := notes.Note{ID: "7", Title: "Планы\nна завтра", Content: "Строка 1\n.Строка 2"}
	var raw bytes.Buffer
	if err := s.writeMessage(&raw, note); err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(&raw)
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subject != "Планы на завтра" {
		t.Fatalf("subject %q, error %v", subject, err)
	}
	body, err := io.ReadAll(quotedprintable.NewReader(msg.Body))
	if err != nil || strings.ReplaceAll(string(body), "\r\n", "\n") != note.Title+"\n\n"+note.Content+"\n" {
		t.Fatalf("body %q, error %v", body, err)
	}
}

func TestLiteralMIMESubject(t *testing.T) {
	s := &smtpSender{from: &mail.Address{Address: "notes@example.test"}, to: &mail.Address{Address: "student@example.test"}}
	const literal = "=?UTF-8?B?SGVsbG8=?="
	for _, title := range []string{literal, strings.Repeat("a", 90) + " " + literal} {
		var raw bytes.Buffer
		if err := s.writeMessage(&raw, notes.Note{Title: title}); err != nil {
			t.Fatal(err)
		}
		msg, err := mail.ReadMessage(&raw)
		if err != nil {
			t.Fatal(err)
		}
		subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
		if err != nil || subject != title {
			t.Errorf("decoded subject %q, want %q, error %v", subject, title, err)
		}
	}
}
