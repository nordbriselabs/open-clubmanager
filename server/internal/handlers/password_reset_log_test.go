package handlers

import (
	"bufio"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Without SMTP the reset link (and so a valid token) used to land in the
// log in clear text, together with the email address (#269).
func TestSendResetEmailWithoutSMTPLogsNoSecret(t *testing.T) {
	logs := captureLog(t)
	api := New(&config.Config{}, nil)

	const token = "0123456789abcdef-secret-token"
	if err := api.sendResetEmail("member@example.org", token); err != nil {
		t.Fatalf("sendResetEmail: %v", err)
	}

	out := logs.String()
	for _, secret := range []string{token, "member@example.org", "reset-password", "token="} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %q: %q", secret, out)
		}
	}
	if !strings.Contains(out, "SMTP not configured") {
		t.Errorf("log does not say that no reset email was sent: %q", out)
	}
}

// The endpoint answers as before and logs neither link nor address.
func TestForgotPasswordWithoutSMTPLogsNoSecret(t *testing.T) {
	_, router, _, _ := newResetTestAPI(t)
	logs := captureLog(t)

	for _, email := range []string{"admin@example.org", "unknown@example.org"} {
		var resp openapi.MessageResponse
		code := doJSON(t, router, http.MethodPost, "/api/v2/auth/forgot-password", map[string]any{"email": email}, &resp)
		if code != http.StatusOK || resp.Message != forgotPasswordMessage {
			t.Errorf("%s: got %d %q, want 200 %q", email, code, resp.Message, forgotPasswordMessage)
		}
	}

	out := logs.String()
	for _, secret := range []string{"admin@example.org", "unknown@example.org", "reset-password", "token="} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %q: %q", secret, out)
		}
	}
}

// fakeSMTP accepts one connection and rejects the recipient with a reply
// that echoes the address, as real servers often do.
func fakeSMTP(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		write("220 fake ESMTP")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				write("250 fake")
			case strings.HasPrefix(cmd, "MAIL"):
				write("250 ok")
			case strings.HasPrefix(cmd, "RCPT"):
				addr := strings.TrimSpace(line[len("RCPT TO:"):])
				write("550 5.1.1 " + addr + ": recipient rejected")
			case strings.HasPrefix(cmd, "QUIT"):
				write("221 bye")
				return
			default:
				write("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// A failed send must not put the address into the log either, even when
// the SMTP server's error message repeats it.
func TestForgotPasswordSMTPErrorLogsNoAddress(t *testing.T) {
	api, router, _, _ := newResetTestAPI(t)
	api.cfg.SMTP = config.SMTPConfig{Host: "127.0.0.1", Port: fakeSMTP(t), From: "club@example.org"}
	logs := captureLog(t)

	var resp openapi.MessageResponse
	code := doJSON(t, router, http.MethodPost, "/api/v2/auth/forgot-password", map[string]any{"email": "admin@example.org"}, &resp)
	if code != http.StatusOK || resp.Message != forgotPasswordMessage {
		t.Fatalf("got %d %q, want 200 %q", code, resp.Message, forgotPasswordMessage)
	}

	out := logs.String()
	if !strings.Contains(out, "failed to send email") || !strings.Contains(out, "550") {
		t.Errorf("log does not report the SMTP error: %q", out)
	}
	for _, secret := range []string{"admin@example.org", "reset-password", "token="} {
		if strings.Contains(out, secret) {
			t.Errorf("log contains %q: %q", secret, out)
		}
	}
}
