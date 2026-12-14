package admin

import (
	"strings"
	"testing"
)

func TestLinkEndpoints(t *testing.T) {
	ts, _ := newTestServer(t, true)
	c := &client{t: t, base: ts.URL}
	body := `{"tallyId":"NEW","companyId":"c1"}`
	for _, path := range []string{"/api/sync/link/preview", "/api/sync/link"} {
		if resp, _ := c.do("POST", path, body, true); resp.StatusCode != 401 {
			t.Fatalf("%s without a login: %d", path, resp.StatusCode)
		}
	}
	c.login("pw-online")
	if resp, _ := c.do("POST", "/api/sync/link", body, false); resp.StatusCode != 403 {
		t.Fatalf("without the request header: %d", resp.StatusCode)
	}
	if resp, _ := c.do("POST", "/api/sync/link", `{"tallyId":"NEW"}`, true); resp.StatusCode != 400 {
		t.Fatalf("without a company: %d", resp.StatusCode)
	}
	// The dry-run provider has nothing to link to, and says so.
	if resp, out := c.do("GET", "/api/sync/link/companies", "", false); resp.StatusCode != 409 || !strings.Contains(out, "NOT_SUPPORTED") {
		t.Fatalf("dry run: %d %s", resp.StatusCode, out)
	}
}
