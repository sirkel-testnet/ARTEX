package db

import (
	"regexp"
	"testing"
)

// The built-in 'delete-type API path' rule matches the entire tool_input JSON string, so the test case directly uses
// Provided in JSON form, consistent with the subject actually received by the Interceptor.
func TestDeleteEndpointPathPattern(t *testing.T) {
	re := regexp.MustCompile(deleteEndpointPathPattern)

	hit := []string{
		`{"command":"curl -s 'http://t.com/api/user/delete?id=1'"}`,    // GET calls delete endpoint
		`{"command":"curl -X POST http://t.com/admin/delete -d id=1"}`, // POST calls delete endpoint
		`{"command":"curl 'http://t.com/api/deleteAll'"}`,
		`{"command":"curl 'http://t.com/api/delete_user?id=1'"}`,
		`{"command":"curl 'http://t.com/api/delete-user?id=1'"}`,
		`{"url":"http://t.com/api/remove?id=1"}`,
		`{"command":"curl http://t.com/files/unlink/3"}`,
		`{"command":"curl http://t.com/api/del?id=2"}`,
		`{"command":"curl -X POST http://t/v1/erase"}`,
		`{"command":"curl http://t/admin/destroyAll"}`, // v1 path rules do not allow suffixes; added here
	}
	for _, s := range hit {
		if !re.MatchString(s) {
			t.Errorf("Should have matched but was allowed: %s", s)
		}
	}

	// The verb must be followed by a delimiter, to avoid mistakenly blocking read-only paths like /delivery and /details.
	miss := []string{
		`{"command":"curl 'http://t.com/api/delivery?id=1'"}`,
		`{"command":"curl 'http://t.com/order/details'"}`,
		`{"command":"curl 'http://t.com/api/delta/sync'"}`,
		`{"command":"curl 'http://t.com/user/delegate'"}`,
		`{"command":"curl 'http://delete.example.com/'"}`, // Delete verb appears in domain rather than path
		`{"command":"curl 'http://t.com/remote/status'"}`,
		`{"command":"nmap -p80 10.0.0.1"}`,
	}
	for _, s := range miss {
		if re.MatchString(s) {
			t.Errorf("False block: %s", s)
		}
	}
}
