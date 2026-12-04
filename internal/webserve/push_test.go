package webserve

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---- helpers ----

// testSubKeys returns browser-style p256dh/auth for a fresh subscription.
func testSubKeys(t *testing.T) (p256dh, auth string) {
	t.Helper()
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a := make([]byte, 16)
	_, _ = rand.Read(a)
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(a)
}

func testSub(t *testing.T, endpoint, user string) Subscription {
	p, a := testSubKeys(t)
	return Subscription{Endpoint: endpoint, P256dh: p, Auth: a, User: user, Label: "Test", Created: time.Now().UTC()}
}

// ---- VAPID ----

func TestVAPIDCreatedOnceWith0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vapid.json")
	k1, err := LoadOrCreateVAPID(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", st.Mode().Perm())
		}
	}
	pub, err := base64.RawURLEncoding.DecodeString(k1.Public)
	if err != nil || len(pub) != 65 {
		t.Fatalf("public key: %v len %d", err, len(pub))
	}
	k2, err := LoadOrCreateVAPID(path)
	if err != nil || k2 != k1 {
		t.Fatalf("second load changed keys: %v", err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateVAPID(path); err == nil {
		t.Error("incomplete file must be an error, not regenerated")
	}
}

func TestPushSubject(t *testing.T) {
	for _, c := range []struct{ explicit, pub, want string }{
		{"mailto:me@x.org", "https://h.example", "mailto:me@x.org"},
		{"", "https://h.example", "https://h.example"},
		{"", "http://h.example", "mailto:admin@localhost"},
		{"", "", "mailto:admin@localhost"},
	} {
		if got := pushSubject(c.explicit, c.pub); got != c.want {
			t.Errorf("%+v = %q", c, got)
		}
	}
}

// ---- store ----

func TestPushStoreCRUDCapAndPermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "push.json")
	s, err := OpenPushStore(path)
	if err != nil {
		t.Fatal(err)
	}
	a := testSub(t, "https://push.example/a", "alice")
	if err := s.Add(a); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
			t.Errorf("mode %v", st.Mode().Perm())
		}
	}
	// Same endpoint replaces, doesn't duplicate.
	a2 := a
	a2.Label = "Renamed"
	if err := s.Add(a2); err != nil || len(s.All()) != 1 || s.All()[0].Label != "Renamed" {
		t.Fatalf("replace: %v %+v", err, s.All())
	}
	if err := s.Add(testSub(t, "https://push.example/b", "bob")); err != nil {
		t.Fatal(err)
	}
	if got := s.ForUser("alice"); len(got) != 1 || got[0].Endpoint != a.Endpoint {
		t.Errorf("ForUser: %+v", got)
	}
	// Another user can't remove alice's.
	if ok, _ := s.Remove(a.Endpoint, "bob"); ok {
		t.Error("bob removed alice's subscription")
	}
	// Persisted.
	s2, err := OpenPushStore(path)
	if err != nil || len(s2.All()) != 2 {
		t.Fatalf("reload: %v %d", err, len(s2.All()))
	}
	if ok, err := s.Remove(a.Endpoint, "alice"); !ok || err != nil {
		t.Fatalf("remove: %v %v", ok, err)
	}
	if ok, _ := s.Remove(a.Endpoint, ""); ok {
		t.Error("removed twice")
	}
	// Cap.
	for i := len(s.All()); i < maxSubscriptions; i++ {
		if err := s.Add(testSub(t, fmt.Sprintf("https://push.example/c%d", i), "alice")); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Add(testSub(t, "https://push.example/over", "alice")); err != ErrTooManySubscriptions {
		t.Errorf("cap: %v", err)
	}
	// Re-registering an existing endpoint still works at the cap.
	if err := s.Add(testSub(t, "https://push.example/b", "bob")); err != nil {
		t.Errorf("replace at cap: %v", err)
	}
}

func TestValidateSubscription(t *testing.T) {
	p, a := testSubKeys(t)
	if _, _, err := validateSubscription("https://fcm.googleapis.com/fcm/send/abc", p, a); err != nil {
		t.Fatalf("valid rejected: %v", err)
	}
	// Padded base64url is canonicalised.
	if gp, ga, err := validateSubscription("https://web.push.apple.com/x", p+"=", a+"=="); err != nil || gp != p || ga != a {
		t.Errorf("padded keys: %v", err)
	}
	for name, c := range map[string][3]string{
		"http":      {"http://fcm.googleapis.com/x", p, a},
		"ip":        {"https://10.0.0.5/x", p, a},
		"localhost": {"https://localhost/x", p, a},
		"bare":      {"https://intranet/x", p, a},
		"userinfo":  {"https://u:p@fcm.googleapis.com/x", p, a},
		"empty":     {"", p, a},
		"long":      {"https://a.example/" + strings.Repeat("x", 2100), p, a},
		"short p":   {"https://a.example/x", "AAAA", a},
		"not b64":   {"https://a.example/x", "!!!", a},
		"short a":   {"https://a.example/x", p, "AAAA"},
		"bad point": {"https://a.example/x", base64.RawURLEncoding.EncodeToString(append([]byte{2}, make([]byte, 64)...)), a},
	} {
		if _, _, err := validateSubscription(c[0], c[1], c[2]); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ---- handler ----

type fakeSender struct {
	mu    sync.Mutex
	calls []Subscription
	err   map[string]error
	got   [][]byte
}

func (f *fakeSender) Send(_ context.Context, sub Subscription, payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, sub)
	f.got = append(f.got, payload)
	return f.err[sub.Endpoint]
}

func pushFixture(t *testing.T) (*fixture, *Push, *fakeSender) {
	t.Helper()
	store, err := OpenPushStore(filepath.Join(t.TempDir(), "push.json"))
	if err != nil {
		t.Fatal(err)
	}
	fs := &fakeSender{err: map[string]error{}}
	p := &Push{Keys: VAPIDKeys{Private: "priv", Public: "PUBKEY"}, Store: store, Sender: fs}
	return newFixture(t, func(o *Options) { o.Push = p }), p, fs
}

func jsonPost(f *fixture, t *testing.T, target, origin string, body any, cookie bool) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	c := f.cookie(t)
	return f.do("POST", target, func(r *http.Request) {
		r.Body = httptestBody(b)
		r.ContentLength = int64(len(b))
		r.Header.Set("Content-Type", "application/json")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if cookie {
			r.AddCookie(c)
		}
	})
}

func httptestBody(b []byte) *nopCloser { return &nopCloser{bytes.NewReader(b)} }

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

func TestPushEndpointsAuthAndOrigin(t *testing.T) {
	f, _, _ := pushFixture(t)
	p, a := testSubKeys(t)
	body := map[string]any{"endpoint": "https://fcm.googleapis.com/x", "keys": map[string]string{"p256dh": p, "auth": a}}
	origin := "http://example.com" // httptest.NewRequest host

	for _, path := range []string{"/api/push/subscribe", "/api/push/unsubscribe", "/api/push/test"} {
		if w := jsonPost(f, t, path, origin, body, false); w.Code != 401 {
			t.Errorf("%s without cookie: %d", path, w.Code)
		}
		if w := jsonPost(f, t, path, "", body, true); w.Code != 403 {
			t.Errorf("%s without origin: %d", path, w.Code)
		}
		if w := jsonPost(f, t, path, "https://evil.example", body, true); w.Code != 403 {
			t.Errorf("%s wrong origin: %d", path, w.Code)
		}
	}
	if w := f.do("GET", "/api/push", nil); w.Code != 401 {
		t.Errorf("GET without cookie: %d", w.Code)
	}
}

func TestPushDisabledWithoutPush(t *testing.T) {
	f := newFixture(t, nil)
	c := f.cookie(t)
	if w := f.do("GET", "/api/push", func(r *http.Request) { r.AddCookie(c) }); w.Code != 404 {
		t.Errorf("got %d", w.Code)
	}
}

func TestPushSubscribeInfoUnsubscribeTest(t *testing.T) {
	f, p, fs := pushFixture(t)
	origin := "http://example.com"
	pk, au := testSubKeys(t)
	ep := "https://fcm.googleapis.com/fcm/send/secret-token"
	body := map[string]any{"endpoint": ep, "keys": map[string]string{"p256dh": pk, "auth": au}, "label": "iPhone Safari"}

	if w := jsonPost(f, t, "/api/push/subscribe", origin, body, true); w.Code != 204 {
		t.Fatalf("subscribe: %d %s", w.Code, w.Body)
	}
	// Someone else's device must not show up for alice.
	_ = p.Store.Add(testSub(t, "https://push.example/bobs", "bob"))

	c := f.cookie(t)
	w := f.do("GET", "/api/push", func(r *http.Request) { r.AddCookie(c) })
	if w.Code != 200 {
		t.Fatalf("info: %d", w.Code)
	}
	var info struct {
		PublicKey  string `json:"publicKey"`
		Subscribed []struct{ ID, Label string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.PublicKey != "PUBKEY" || len(info.Subscribed) != 1 || info.Subscribed[0].Label != "iPhone Safari" {
		t.Errorf("info: %+v", info)
	}
	if strings.Contains(w.Body.String(), "secret-token") || strings.Contains(w.Body.String(), "bobs") {
		t.Error("info leaks endpoints")
	}

	// Bad bodies.
	if w := jsonPost(f, t, "/api/push/subscribe", origin, map[string]any{"endpoint": "http://x.example/", "keys": map[string]string{}}, true); w.Code != 400 {
		t.Errorf("invalid: %d", w.Code)
	}
	big := map[string]any{"endpoint": ep, "label": strings.Repeat("a", 9000)}
	if w := jsonPost(f, t, "/api/push/subscribe", origin, big, true); w.Code != 400 {
		t.Errorf("oversize: %d", w.Code)
	}

	// Test notification only goes to alice's device.
	w = jsonPost(f, t, "/api/push/test", origin, struct{}{}, true)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"failed":0,"sent":1}` {
		t.Errorf("test: %d %s", w.Code, w.Body)
	}
	if len(fs.calls) != 1 || fs.calls[0].Endpoint != ep {
		t.Errorf("sent to %+v", fs.calls)
	}
	fs.err[ep] = fmt.Errorf("boom")
	w = jsonPost(f, t, "/api/push/test", origin, struct{}{}, true)
	if strings.TrimSpace(w.Body.String()) != `{"failed":1,"sent":0}` {
		t.Errorf("failed test: %s", w.Body)
	}

	// Unsubscribe: can't remove bob's, can remove own.
	jsonPost(f, t, "/api/push/unsubscribe", origin, map[string]string{"endpoint": "https://push.example/bobs"}, true)
	if len(p.Store.ForUser("bob")) != 1 {
		t.Error("alice removed bob's subscription")
	}
	if w := jsonPost(f, t, "/api/push/unsubscribe", origin, map[string]string{"endpoint": ep}, true); w.Code != 204 {
		t.Errorf("unsubscribe: %d", w.Code)
	}
	if len(p.Store.ForUser("alice")) != 0 {
		t.Error("not removed")
	}
}

func TestServiceWorkerPublic(t *testing.T) {
	f := newFixture(t, func(o *Options) {
		o.Static = fstestMap("sw.js", "self.x=1")
	})
	w := f.do("GET", "/sw.js", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/javascript" || w.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("sw.js: %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
	}
}

// ---- sending against a fake push service ----

func TestWebPushSenderHeadersAndGone(t *testing.T) {
	keys, err := LoadOrCreateVAPID(filepath.Join(t.TempDir(), "vapid.json"))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var hdr http.Header
	var bodyLen int
	status := 201
	svc := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		hdr = r.Header.Clone()
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		bodyLen = b.Len()
		w.WriteHeader(status)
	}))
	defer svc.Close()

	store, _ := OpenPushStore(filepath.Join(t.TempDir(), "push.json"))
	sub := testSub(t, svc.URL+"/send/secret", "alice")
	_ = store.Add(sub)
	p := &Push{Keys: keys, Store: store, Sender: NewWebPushSender(keys, "mailto:ops@example.com", svc.Client())}

	sent, failed := p.Broadcast(context.Background(), PushPayload{Title: "t", Body: "b", Tag: "h/$1", Host: "h", Session: "$1"})
	if sent != 1 || failed != 0 {
		t.Fatalf("sent=%d failed=%d", sent, failed)
	}
	mu.Lock()
	if hdr.Get("TTL") != "300" || hdr.Get("Urgency") != "high" || hdr.Get("Content-Encoding") != "aes128gcm" {
		t.Errorf("headers: %v", hdr)
	}
	if auth := hdr.Get("Authorization"); !strings.HasPrefix(auth, "vapid t=") || !strings.Contains(auth, ", k="+keys.Public) {
		t.Errorf("authorization: %q", auth)
	}
	if bodyLen < 86 {
		t.Errorf("body too small to be aes128gcm: %d", bodyLen)
	}
	status = 410
	mu.Unlock()

	sent, failed = p.Broadcast(context.Background(), PushPayload{Title: "t"})
	if sent != 0 || failed != 1 {
		t.Errorf("410: sent=%d failed=%d", sent, failed)
	}
	if len(store.All()) != 0 {
		t.Error("410 did not remove the subscription")
	}

	// 5xx fails but keeps the subscription.
	_ = store.Add(sub)
	mu.Lock()
	status = 503
	mu.Unlock()
	if _, failed = p.Broadcast(context.Background(), PushPayload{Title: "t"}); failed != 1 || len(store.All()) != 1 {
		t.Errorf("503: failed=%d subs=%d", failed, len(store.All()))
	}
	// 404 removes too.
	mu.Lock()
	status = 404
	mu.Unlock()
	p.Broadcast(context.Background(), PushPayload{Title: "t"})
	if len(store.All()) != 0 {
		t.Error("404 did not remove the subscription")
	}
}

func TestScrubErr(t *testing.T) {
	ep := "https://push.example/send/SECRET"
	got := scrubErr(fmt.Errorf(`Post "%s": dial tcp: refused`, ep), ep)
	if strings.Contains(got, "SECRET") || !strings.Contains(got, "push.example") {
		t.Errorf("%q", got)
	}
}
