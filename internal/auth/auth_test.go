package auth

import (
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := VerifyPassword(h, "correct horse battery staple"); err != nil || !ok {
		t.Errorf("VerifyPassword(correct) = %v, %v", ok, err)
	}
	if ok, _ := VerifyPassword(h, "wrong"); ok {
		t.Error("VerifyPassword(wrong) = true")
	}
	h2, _ := HashPassword("correct horse battery staple")
	if h == h2 {
		t.Error("hashes are not salted")
	}
	if _, err := VerifyPassword("$2a$10$bcrypt", "x"); err == nil {
		t.Error("expected error for non-argon2id hash")
	}
}

func TestTokens(t *testing.T) {
	a, b := RandomToken(), RandomToken()
	if a == b || len(a) < 40 {
		t.Errorf("weak tokens %q %q", a, b)
	}
	if !TokensEqual(a, a) || TokensEqual(a, b) || TokensEqual("", "") {
		t.Error("TokensEqual wrong")
	}
	if HashToken(a) == a || len(HashToken(a)) != 64 {
		t.Error("HashToken wrong")
	}
}

func TestRateLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	rl := NewRateLimiter(3, time.Minute)
	rl.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if ok, _ := rl.Allowed("1.2.3.4"); !ok {
			t.Fatalf("attempt %d refused", i)
		}
		rl.Fail("1.2.3.4")
	}
	if ok, wait := rl.Allowed("1.2.3.4"); ok || wait <= 0 {
		t.Error("4th attempt allowed")
	}
	if ok, _ := rl.Allowed("5.6.7.8"); !ok {
		t.Error("other IP refused")
	}
	now = now.Add(61 * time.Second)
	if ok, _ := rl.Allowed("1.2.3.4"); !ok {
		t.Error("not allowed after window")
	}
	rl.Fail("1.2.3.4")
	rl.Reset("1.2.3.4")
	if ok, _ := rl.Allowed("1.2.3.4"); !ok {
		t.Error("not allowed after reset")
	}
}

func TestClientIP(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("172.16.0.0/12")}
	cases := []struct {
		remote, xff, want string
	}{
		{"203.0.113.5:1234", "", "203.0.113.5"},
		{"203.0.113.5:1234", "1.1.1.1", "203.0.113.5"},        // untrusted peer: XFF ignored
		{"172.18.0.2:1234", "1.1.1.1", "1.1.1.1"},             // trusted proxy
		{"172.18.0.2:1234", "9.9.9.9, 1.1.1.1", "1.1.1.1"},    // right-most untrusted
		{"172.18.0.2:1234", "1.1.1.1, 172.18.0.3", "1.1.1.1"}, // skip trusted hops
		{"172.18.0.2:1234", "garbage", "172.18.0.2"},          // invalid -> peer
		{"[::ffff:172.18.0.2]:1234", "2.2.2.2", "2.2.2.2"},    // v4-mapped peer
		{"172.18.0.2:1234", "", "172.18.0.2"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := ClientIP(r, trusted); got != c.want {
			t.Errorf("ClientIP(%s, %q) = %s, want %s", c.remote, c.xff, got, c.want)
		}
	}
}
