package handlers

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// The app has a text of its own for a name that is too long (NAME_TOO_LONG).
func TestNameTooLongFailure(t *testing.T) {
	status, out := codedFailure(acl.CheckNames("Anna", strings.Repeat("x", acl.MaxName+1)))
	if status != http.StatusBadRequest || out.Code == nil || *out.Code != "NAME_TOO_LONG" {
		t.Errorf("status %d, %+v", status, out)
	}
}
