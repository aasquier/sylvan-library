package main

import (
	"strings"
	"testing"
)

// `users invite` hands the deployment's base URL to the link it mails, and
// refuses when there is none.
//
// The command used to pass an empty string here, as did every route that
// mails a link, so from 2026-08-22 to 2026-12-06 the deployed instance mailed
// `/auth/claim#token=...` -- a path with no host -- and reported every send a
// success. The console sender in this fixture prints the message to the test
// process's own stderr rather than posting it, so what this test can read is
// the command's verdict -- refused, or invited -- and `TestALinkWithNowhere
// ToPointIsRefusedBeforeATokenIsSpent` in `internal/auth` reads the link.
func TestUsersInviteMailsALinkThatPointsAtTheDeployment(t *testing.T) {
	t.Parallel()
	d := scratchDeployment(t)
	seedAccount(t, d, "keeper", "--admin")

	d.BaseURL = ""
	out, err := d.run(t, "users", "invite", "visitor@example.com")
	if err == nil {
		t.Fatalf("an invite with no base URL was reported sent:\n%s", out)
	}
	if !strings.Contains(err.Error(), "MTGLAB_BASE_URL") {
		t.Errorf("the refusal does not name the setting: %v", err)
	}

	// With one, the link goes out pointing at it. A refused invite above
	// still created the account, so this is the re-issue path -- the same
	// one a maintainer takes after setting the variable.
	d.BaseURL = "https://example.test"
	out, err = d.run(t, "users", "invite", "visitor@example.com")
	if err != nil {
		t.Fatalf("re-issuing the invite: %v\n%s", err, out)
	}
	if !strings.Contains(out, "invited visitor") {
		t.Errorf("the re-issue reported:\n%s", out)
	}
}
