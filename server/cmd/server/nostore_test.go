package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// The webview must not keep club data in its cache on disk (#961). This asks
// the real server, so it also covers the order of the middlewares in serve.
func TestNoAnswerMayBeCached(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeFiles(t, filepath.Dir(dbPath), map[string]string{"club.db": databaseBytes(t)})
	port := freePort(t)
	load := testConfig(t, port, dbPath)
	stop, result := start(t, func() (config.Config, error) {
		cfg, err := load()
		cfg.AdminEmail, cfg.AdminPassword = "admin@example.org", "not a hash"
		return cfg, err
	}, 0)
	t.Cleanup(func() {
		stop <- syscall.SIGTERM
		if err := waitFor(t, result); err != nil {
			t.Errorf("run: %v", err)
		}
	})
	waitUntilTaken(t, port)

	admin, err := auth.NewToken("admin@example.org", openapi.ADMIN, "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	client := http.Client{Timeout: testTimeout}
	// ask sends a request, checks status and header, and returns the body.
	ask := func(t *testing.T, method, path, body, token string, header map[string]string, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for name, value := range header {
			if name == "Host" {
				req.Host = value
			}
			req.Header.Set(name, value)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		content, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != want {
			t.Errorf("status = %d, want %d: %.200s", res.StatusCode, want, content)
		}
		if got := res.Header.Values("Cache-Control"); len(got) != 1 || got[0] != "no-store" {
			t.Errorf("Cache-Control = %q, want no-store once", got)
		}
		return content
	}

	var member openapi.Member
	created := ask(t, http.MethodPost, "/api/v2/members",
		`{"number":7,"firstName":"Ada","lastName":"Example","email":"ada@example.org","gender":"female","birthday":"1976-05-04T00:00:00Z"}`, admin, nil, http.StatusCreated)
	if err := json.Unmarshal(created, &member); err != nil {
		t.Fatal(err)
	}

	for name, tc := range map[string]struct {
		method, path, body string
		anonymous          bool
		header             map[string]string
		want               int
		contains           string
	}{
		"list":                        {path: "/api/v2/members", want: 200, contains: "Ada"},
		"single record with ETag":     {path: "/api/v2/members/" + member.Id, want: 200, contains: "Ada"},
		"route outside the spec":      {path: "/api/v2/qualifications", want: 200},
		"public":                      {path: "/api/v2/setup/status", anonymous: true, want: 200},
		"export of a member":          {path: "/api/v2/members/" + member.Id + "/data-export?format=json", want: 200, contains: "Ada"},
		"CSV export":                  {path: "/api/v2/jubilees?from=2026-01-01&to=2026-12-31&format=csv", want: 200, contains: "Ada"},
		"PDF export":                  {path: "/api/v2/attendance/export?from=2026-01-01&to=2026-01-31&format=pdf", want: 200, contains: "%PDF"},
		"calendar export":             {path: "/api/v2/calendar.ics", want: 200, contains: "BEGIN:VCALENDAR"},
		"backup of the database":      {method: http.MethodPost, path: "/api/v2/system/backup", want: 200, contains: "PK"},
		"error as JSON":               {path: "/api/v2/members/unknown", want: 404, contains: "error"},
		"refused input":               {method: http.MethodPost, path: "/api/v2/members", body: "{", want: 400},
		"no login":                    {path: "/api/v2/members", anonymous: true, want: 401},
		"unknown path":                {path: "/api/v2/nothing-here", want: 404},
		"unknown method":              {method: http.MethodPatch, path: "/api/v2/jubilees", want: 405},
		"refused host":                {path: "/api/v2/members", header: map[string]string{"Host": "attacker.example"}, want: 421},
		"refused origin":              {path: "/api/v2/members", header: map[string]string{"Origin": "https://attacker.example"}, want: 403},
		"preflight":                   {method: http.MethodOptions, path: "/api/v2/members", anonymous: true, header: map[string]string{"Origin": "tauri://localhost"}, want: 204},
		"handler sets the header too": {path: "/api/v2/reports/members?from=2026-01-01&to=2026-12-31&status=active&columns=name&format=csv", want: 200, contains: "Ada"},
	} {
		t.Run(name, func(t *testing.T) {
			method, token := tc.method, admin
			if method == "" {
				method = http.MethodGet
			}
			if tc.anonymous {
				token = ""
			}
			if body := ask(t, method, tc.path, tc.body, token, tc.header, tc.want); !strings.Contains(string(body), tc.contains) {
				t.Errorf("the answer lacks %q: %.200s", tc.contains, body)
			}
		})
	}
}
