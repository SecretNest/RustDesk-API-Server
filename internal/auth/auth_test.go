package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestValidatePassword(t *testing.T) {
	cases := []struct {
		pw string
		ok bool
	}{
		{"", false},
		{"1234567", false},
		{"12345678", true},
		{strings.Repeat("a", 72), true},
		{strings.Repeat("a", 73), false},
		{strings.Repeat("é", 37), false}, // 74 bytes: the limit is bytes, not characters
	}
	for _, c := range cases {
		if err := ValidatePassword(c.pw); (err == nil) != c.ok {
			t.Errorf("ValidatePassword(%d bytes) = %v, want ok = %v", len(c.pw), err, c.ok)
		}
	}
}

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if h == "correct horse" || !CheckPassword(h, "correct horse") {
		t.Fatal("hash does not verify")
	}
	if CheckPassword(h, "wrong horse") || CheckPassword("not-a-hash", "x") || CheckPassword(h, strings.Repeat("a", 100)) {
		t.Fatal("a wrong password verified")
	}
	if _, err := HashPassword(strings.Repeat("a", 73)); err == nil {
		t.Fatal("hashing an over-long password must fail, not truncate")
	}
}

func TestTokens(t *testing.T) {
	tok, hash, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	tok2, _, _ := NewToken()
	if len(tok) < 40 || tok == tok2 {
		t.Fatalf("weak tokens: %q %q", tok, tok2)
	}
	if hash == tok || hash != HashToken(tok) || len(hash) != 64 {
		t.Fatalf("hash mismatch: %q", hash)
	}
}

func TestThrottle(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewThrottle(3, time.Minute, func() time.Time { return now })

	th.Fail("Alice")
	th.Fail("alice")
	if th.Locked("alice") {
		t.Fatal("locked before reaching the limit")
	}
	th.Fail("ALICE")
	if !th.Locked("alice") || !th.Locked("Alice") {
		t.Fatal("not locked after 3 failures (names are case-insensitive)")
	}
	if th.Locked("bob") {
		t.Fatal("another user was locked")
	}

	now = now.Add(61 * time.Second)
	if th.Locked("alice") {
		t.Fatal("still locked after the lock period")
	}

	th.Fail("alice")
	th.Fail("alice")
	th.Reset("alice")
	th.Fail("alice")
	th.Fail("alice")
	if th.Locked("alice") {
		t.Fatal("Reset did not clear the failure count")
	}
}

func TestThrottleIsBounded(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewThrottle(3, time.Minute, func() time.Time { return now })
	for i := 0; i < 3*maxEntries; i++ {
		th.Fail(fmt.Sprintf("user-%d", i))
	}
	if n := len(th.entries); n > maxEntries {
		t.Fatalf("throttle tracks %d names, want at most %d", n, maxEntries)
	}
}

// Login is unauthenticated, so the names it feeds the throttle are attacker-controlled.
// A name too long to belong to any account must not be stored.
func TestThrottleIgnoresOversizedNames(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewThrottle(3, time.Minute, func() time.Time { return now })
	huge := strings.Repeat("x", 1<<20)
	for i := 0; i < 5; i++ {
		th.Fail(huge)
	}
	if n := len(th.entries); n != 0 {
		t.Fatalf("throttle stored %d oversized names", n)
	}
	if th.Locked(huge) {
		t.Fatal("an oversized name reports as locked")
	}
}

// Flooding the throttle with other names must not release a lock that is in force.
func TestThrottleFloodKeepsActiveLocks(t *testing.T) {
	now := time.Unix(1000, 0)
	th := NewThrottle(3, time.Minute, func() time.Time { return now })
	for i := 0; i < 3; i++ {
		th.Fail("victim")
	}
	for i := 0; i < 3*maxEntries; i++ {
		th.Fail(fmt.Sprintf("user-%d", i))
	}
	if !th.Locked("victim") {
		t.Fatal("flooding the throttle released an active lock")
	}
	if n := len(th.entries); n > maxEntries {
		t.Fatalf("throttle tracks %d names, want at most %d", n, maxEntries)
	}
}
