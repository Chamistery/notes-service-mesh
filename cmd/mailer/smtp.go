package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"notes/internal/notes"
)

type smtpSender struct {
	addr string
	tls  *tls.Config
	auth smtp.Auth
	from *mail.Address
	to   *mail.Address
}

func loadSMTP() (*smtpSender, error) {
	addr := env("SMTP_ADDR", "smtp:1025")
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host == "" || port == "" {
		return nil, errors.New("SMTP_ADDR must contain host:port")
	}
	config := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if file := env("SMTP_CA_FILE", "/tls/ca.crt"); file != "" {
		pem, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("read SMTP CA: %w", err)
		}
		config.RootCAs = x509.NewCertPool()
		if !config.RootCAs.AppendCertsFromPEM(pem) {
			return nil, errors.New("SMTP_CA_FILE contains no certificates")
		}
	}
	from, err := mail.ParseAddress(env("MAIL_FROM", "notes@example.test"))
	if err != nil {
		return nil, fmt.Errorf("MAIL_FROM: %w", err)
	}
	to, err := mail.ParseAddress(env("MAIL_TO", "student@example.test"))
	if err != nil {
		return nil, fmt.Errorf("MAIL_TO: %w", err)
	}
	s := &smtpSender{addr: addr, tls: config, from: from, to: to}
	user, password := os.Getenv("SMTP_USERNAME"), os.Getenv("SMTP_PASSWORD")
	if (user == "") != (password == "") {
		return nil, errors.New("set both SMTP_USERNAME and SMTP_PASSWORD")
	}
	if user != "" {
		s.auth = smtp.PlainAuth("", user, password, host)
	}
	return s, nil
}

func (s *smtpSender) send(ctx context.Context, note notes.Note) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	dialer := tls.Dialer{Config: s.tls}
	conn, err := dialer.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	client, err := smtp.NewClient(conn, s.tls.ServerName)
	if err != nil {
		return err
	}
	if s.auth != nil {
		if err := client.Auth(s.auth); err != nil {
			return err
		}
	}
	if err := client.Mail(s.from.Address); err != nil {
		return err
	}
	if err := client.Rcpt(s.to.Address); err != nil {
		return err
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	if err := s.writeMessage(data, note); err != nil {
		return err
	}
	if err := data.Close(); err != nil { // SMTP server's final reply to DATA
		return err
	}
	_ = client.Quit() // The server has already accepted the message.
	return nil
}

func (s *smtpSender) writeMessage(w io.Writer, note notes.Note) error {
	words := strings.FieldsFunc(note.Title, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) })
	title := []rune(strings.Join(words, " "))
	if len(title) > 120 {
		title = append(title[:119], '…')
	}
	// Encode ASCII too: a literal title may itself look like an encoded-word.
	// Eleven code points use at most 44 UTF-8 bytes and fit one RFC 2047 word.
	var encodedWords []string
	for part := range slices.Chunk(title, 11) {
		encoded := base64.StdEncoding.EncodeToString([]byte(string(part)))
		encodedWords = append(encodedWords, "=?utf-8?B?"+encoded+"?=")
	}
	subject := strings.Join(encodedWords, "\r\n ")
	_, err := fmt.Fprintf(w, "From: %s\r\nTo: %s\r\nDate: %s\r\nSubject: %s\r\n"+
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n"+
		"Content-Transfer-Encoding: quoted-printable\r\n\r\n",
		s.from.String(), s.to.String(), time.Now().Format(time.RFC1123Z), subject)
	if err != nil {
		return err
	}
	body := quotedprintable.NewWriter(w)
	if _, err := fmt.Fprintf(body, "%s\n\n%s\n", note.Title, note.Content); err != nil {
		return err
	}
	return body.Close()
}
