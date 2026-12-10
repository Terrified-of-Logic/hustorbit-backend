package server

import (
	"testing"
	"time"
)

func TestLoginLimiterBlocksAfterNicknameFailures(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	limiter := newLoginLimiter()
	limiter.now = func() time.Time { return now }

	for range loginMaxPerNickname {
		if limiter.blocked("Alice", "1.1.1.1") > 0 {
			t.Fatal("blocked before reaching the limit")
		}
		limiter.fail("Alice", "1.1.1.1")
	}
	// 同一昵称换 IP、换大小写都应被拦住。
	if limiter.blocked("alice", "2.2.2.2") == 0 {
		t.Fatal("nickname limit not enforced across IPs")
	}
	if limiter.blocked("bob", "2.2.2.2") > 0 {
		t.Fatal("other nicknames should not be affected")
	}
	now = now.Add(loginWindow)
	if limiter.blocked("alice", "2.2.2.2") > 0 {
		t.Fatal("limit should expire after the window")
	}
}

func TestLoginLimiterIPLimitSurvivesSuccess(t *testing.T) {
	limiter := newLoginLimiter()
	for i := range loginMaxPerIP {
		limiter.fail(string(rune('a'+i%26))+"user", "9.9.9.9")
	}
	limiter.succeed("attacker")
	if limiter.blocked("someone", "9.9.9.9") == 0 {
		t.Fatal("a successful login must not reset the IP limit")
	}
}
