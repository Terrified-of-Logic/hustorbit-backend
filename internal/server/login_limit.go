package server

import (
	"strings"
	"sync"
	"time"
)

// 登录失败限流：同一昵称、同一 IP 分别计数，任一超限即暂时拒绝。
// 只计失败次数。登录成功只清该昵称的计数，不清 IP 计数，
// 否则攻击者可以用自己的账号登录一次来重置 IP 限额。
// 计数在内存里，重启清零；单实例部署足够，多实例需要换成共享存储。
const (
	loginWindow         = 15 * time.Minute
	loginMaxPerNickname = 5
	loginMaxPerIP       = 20
)

type loginLimiter struct {
	mu      sync.Mutex
	entries map[string]*loginEntry
	now     func() time.Time
}

type loginEntry struct {
	failures int
	resetAt  time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{entries: map[string]*loginEntry{}, now: time.Now}
}

func nicknameKey(nickname string) string { return "n:" + strings.ToLower(strings.TrimSpace(nickname)) }
func ipKey(ip string) string             { return "i:" + ip }

// blocked 返回还需等待多久；0 表示可以尝试。
func (l *loginLimiter) blocked(nickname, ip string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	wait := time.Duration(0)
	for key, limit := range map[string]int{nicknameKey(nickname): loginMaxPerNickname, ipKey(ip): loginMaxPerIP} {
		entry := l.entries[key]
		if entry == nil || !now.Before(entry.resetAt) {
			continue
		}
		if entry.failures >= limit {
			if remaining := entry.resetAt.Sub(now); remaining > wait {
				wait = remaining
			}
		}
	}
	return wait
}

func (l *loginLimiter) fail(nickname, ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	l.sweep(now)
	for _, key := range []string{nicknameKey(nickname), ipKey(ip)} {
		entry := l.entries[key]
		if entry == nil || !now.Before(entry.resetAt) {
			entry = &loginEntry{resetAt: now.Add(loginWindow)}
			l.entries[key] = entry
		}
		entry.failures++
	}
}

func (l *loginLimiter) succeed(nickname string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, nicknameKey(nickname))
}

// sweep 清掉过期条目，防止内存随失败请求无限增长。
func (l *loginLimiter) sweep(now time.Time) {
	if len(l.entries) < 4096 {
		return
	}
	for key, entry := range l.entries {
		if !now.Before(entry.resetAt) {
			delete(l.entries, key)
		}
	}
}
