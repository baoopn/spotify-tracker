package admin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/clerk/clerk-sdk-go/v2"
)

// Raw bodies (a proxy's error page) are never logged; Clerk's own errors and
// timeouts stay.
func TestCleanErr(t *testing.T) {
	clerkServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("<html>ann@example.com secret</html>"))
	})
	a, _ := newTestAuth(t, nil)
	d := NewLinkDirectory(a)
	ctx := context.Background()
	_, lookupErr := d.Lookup(ctx, "ann@example.com")
	_, createErr := d.Create(ctx, "ann@example.com")
	_, _, _, findErr := sdkListenerClerk{}.FindUser(ctx, "ann@example.com")
	_, _, inviteErr := sdkListenerClerk{}.Invite(ctx, "ann@example.com", "", false)
	_, _, roleErr := sdkListenerClerk{}.UserRole(ctx, "user_a")
	_, authErr := a.lookup(ctx, "user_a", "")
	for name, err := range map[string]error{"lookup": lookupErr, "create": createErr,
		"find": findErr, "invite": inviteErr, "role": roleErr, "set role": sdkListenerClerk{}.SetRole(ctx, "user_a", nil),
		"revoke": sdkListenerClerk{}.RevokeInvitation(ctx, "inv_1"), "auth": authErr} {
		if err == nil || strings.Contains(err.Error(), "secret") || !errors.Is(err, errClerkReply) {
			t.Errorf("%s = %v", name, err)
		}
	}
	apiErr := &clerk.APIErrorResponse{HTTPStatusCode: 422}
	for _, err := range []error{apiErr, context.Canceled, context.DeadlineExceeded, &net.OpError{Op: "dial", Err: errors.New("refused")}} {
		if got := cleanErr(err); !errors.Is(got, err) {
			t.Errorf("%v became %v", err, got)
		}
	}
	if cleanErr(nil) != nil {
		t.Error("nil")
	}
}
