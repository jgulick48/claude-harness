package webserve

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SherClockHolmes/webpush-go"
)

const (
	maxSubscriptions = 50
	pushTTLSeconds   = 300
	pushSendTimeout  = 10 * time.Second
	maxPushBody      = 8 << 10
)

// ErrSubscriptionGone is returned by a Sender when the push service says the
// subscription no longer exists (HTTP 404 or 410).
var ErrSubscriptionGone = errors.New("push subscription gone")

// ErrTooManySubscriptions is returned by PushStore.Add past the cap.
var ErrTooManySubscriptions = errors.New("too many push subscriptions")

// ---- VAPID keys ----

// VAPIDKeys is the server's application identity for Web Push.
type VAPIDKeys struct {
	Private string `json:"private"` // base64url, 32 bytes
	Public  string `json:"public"`  // base64url, uncompressed P-256 point
}

// LoadOrCreateVAPID reads the key pair from path, generating it (0600) when
// the file is missing. An existing file is never overwritten.
func LoadOrCreateVAPID(path string) (VAPIDKeys, error) {
	var k VAPIDKeys
	b, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(b, &k); err != nil {
			return k, fmt.Errorf("%s: %w", path, err)
		}
		if k.Private == "" || k.Public == "" {
			return k, fmt.Errorf("%s: incomplete VAPID key pair", path)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return k, err
	}
	priv, pub, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return k, err
	}
	k = VAPIDKeys{Private: priv, Public: pub}
	out, _ := json.MarshalIndent(k, "", "  ")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) { // lost a race: use the winner's keys
			return LoadOrCreateVAPID(path)
		}
		return k, err
	}
	if _, err := f.Write(append(out, '\n')); err != nil {
		f.Close()
		return k, err
	}
	return k, f.Close()
}

// pushSubject picks the VAPID subject: HARNESS_PUSH_SUBJECT, else the public
// URL when it is https, else a placeholder mailto.
func pushSubject(explicit, publicURL string) string {
	if s := strings.TrimSpace(explicit); s != "" {
		return s
	}
	if strings.HasPrefix(strings.ToLower(publicURL), "https://") {
		return publicURL
	}
	return "mailto:admin@localhost"
}

// ---- subscription store ----

// Subscription is one device's push registration.
type Subscription struct {
	Endpoint string    `json:"endpoint"`
	P256dh   string    `json:"p256dh"`
	Auth     string    `json:"auth"`
	User     string    `json:"user"`
	Label    string    `json:"label"`
	Created  time.Time `json:"created"`
}

// endpointID is a stable, non-secret handle for an endpoint (the endpoint URL
// itself is a capability, so it is not sent back to the browser).
func endpointID(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:8])
}

// PushStore is the subscription list backed by push.json.
type PushStore struct {
	path string
	mu   sync.Mutex
	subs []Subscription
}

// OpenPushStore loads path (a missing file is an empty store).
func OpenPushStore(path string) (*PushStore, error) {
	s := &PushStore{path: path}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.subs); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// save writes the list atomically. Caller holds s.mu.
func (s *PushStore) save() error {
	b, err := json.MarshalIndent(s.subs, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".push-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path)
}

// Add stores sub, replacing any registration with the same endpoint.
func (s *PushStore) Add(sub Subscription) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.subs {
		if s.subs[i].Endpoint == sub.Endpoint {
			old := s.subs
			s.subs = append([]Subscription(nil), old...)
			s.subs[i] = sub
			if err := s.save(); err != nil {
				s.subs = old
				return err
			}
			return nil
		}
	}
	if len(s.subs) >= maxSubscriptions {
		return ErrTooManySubscriptions
	}
	s.subs = append(s.subs, sub)
	if err := s.save(); err != nil {
		s.subs = s.subs[:len(s.subs)-1]
		return err
	}
	return nil
}

// Remove deletes the subscription with this endpoint; when user is not empty
// it must belong to that user. Reports whether something was removed.
func (s *PushStore) Remove(endpoint, user string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.subs {
		if s.subs[i].Endpoint != endpoint || (user != "" && s.subs[i].User != user) {
			continue
		}
		old := s.subs
		s.subs = append(append([]Subscription(nil), old[:i]...), old[i+1:]...)
		if err := s.save(); err != nil {
			s.subs = old
			return false, err
		}
		return true, nil
	}
	return false, nil
}

// All returns a copy of every subscription.
func (s *PushStore) All() []Subscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Subscription(nil), s.subs...)
}

// ForUser returns a copy of one user's subscriptions, oldest first.
func (s *PushStore) ForUser(user string) []Subscription {
	var out []Subscription
	for _, sub := range s.All() {
		if sub.User == user {
			out = append(out, sub)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// ---- validation ----

// decodeB64URL accepts base64url with or without padding.
func decodeB64URL(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimRight(s, "="))
}

// validateSubscription checks a browser PushSubscription and returns the
// canonical (unpadded base64url) keys.
func validateSubscription(endpoint, p256dh, auth string) (p, a string, err error) {
	if len(endpoint) > 2048 {
		return "", "", errors.New("endpoint too long")
	}
	u, perr := url.Parse(endpoint)
	if perr != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return "", "", errors.New("endpoint must be an https URL")
	}
	host := strings.ToLower(u.Hostname())
	// The server will POST to this URL: refuse literal IPs and local names so
	// a signed-in user can't aim it at the internal network.
	if net.ParseIP(host) != nil || host == "localhost" || strings.HasSuffix(host, ".localhost") || !strings.Contains(host, ".") {
		return "", "", errors.New("endpoint host not allowed")
	}
	pb, e1 := decodeB64URL(p256dh)
	if e1 != nil || len(pb) != 65 || pb[0] != 4 {
		return "", "", errors.New("invalid p256dh key")
	}
	ab, e2 := decodeB64URL(auth)
	if e2 != nil || len(ab) != 16 {
		return "", "", errors.New("invalid auth secret")
	}
	return base64.RawURLEncoding.EncodeToString(pb), base64.RawURLEncoding.EncodeToString(ab), nil
}

// ---- sending ----

// PushPayload is the JSON the service worker receives.
type PushPayload struct {
	Title   string `json:"title"`
	Body    string `json:"body"`
	Tag     string `json:"tag,omitempty"`
	Host    string `json:"host,omitempty"`
	Session string `json:"session,omitempty"`
}

// Sender delivers one payload to one subscription. It returns
// ErrSubscriptionGone when the subscription should be forgotten.
type Sender interface {
	Send(ctx context.Context, sub Subscription, payload []byte) error
}

type webpushSender struct {
	keys    VAPIDKeys
	subject string
	client  webpush.HTTPClient
}

// NewWebPushSender returns a Sender that encrypts (RFC 8291) and signs
// (VAPID) with webpush-go. client may be nil.
func NewWebPushSender(keys VAPIDKeys, subject string, client webpush.HTTPClient) Sender {
	if client == nil {
		client = &http.Client{Timeout: pushSendTimeout}
	}
	// The library treats anything not starting with "https:" as an email.
	subject = strings.TrimPrefix(subject, "mailto:")
	return &webpushSender{keys: keys, subject: subject, client: client}
}

func (w *webpushSender) Send(ctx context.Context, sub Subscription, payload []byte) error {
	resp, err := webpush.SendNotificationWithContext(ctx, payload, &webpush.Subscription{
		Endpoint: sub.Endpoint, Keys: webpush.Keys{P256dh: sub.P256dh, Auth: sub.Auth},
	}, &webpush.Options{
		HTTPClient: w.client, Subscriber: w.subject, VAPIDPublicKey: w.keys.Public,
		VAPIDPrivateKey: w.keys.Private, TTL: pushTTLSeconds, Urgency: webpush.UrgencyHigh,
	})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrSubscriptionGone
	case resp.StatusCode >= 300:
		return fmt.Errorf("push service answered %s", resp.Status)
	}
	return nil
}

// Push ties the key pair, the store and a Sender together.
type Push struct {
	Keys   VAPIDKeys
	Store  *PushStore
	Sender Sender
	Logger *slog.Logger
}

func (p *Push) logger() *slog.Logger {
	if p.Logger != nil {
		return p.Logger
	}
	return slog.New(slog.DiscardHandler)
}

// SendTo delivers payload to subs concurrently, each with a 10 s timeout,
// dropping subscriptions the push service reports gone. It returns how many
// were delivered and how many failed.
func (p *Push) SendTo(ctx context.Context, subs []Subscription, payload PushPayload) (sent, failed int) {
	body, _ := json.Marshal(payload)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, sub := range subs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, pushSendTimeout)
			defer cancel()
			err := p.Sender.Send(cctx, sub, body)
			if err == nil {
				mu.Lock()
				sent++
				mu.Unlock()
				return
			}
			if errors.Is(err, ErrSubscriptionGone) {
				if _, rerr := p.Store.Remove(sub.Endpoint, ""); rerr != nil {
					p.logger().Warn("push: removing expired subscription", "err", rerr)
				}
			}
			p.logger().Warn("push failed", "endpoint_host", endpointHost(sub.Endpoint), "user", sub.User, "err", scrubErr(err, sub.Endpoint))
			mu.Lock()
			failed++
			mu.Unlock()
		}()
	}
	wg.Wait()
	return sent, failed
}

// Broadcast sends payload to every subscription.
func (p *Push) Broadcast(ctx context.Context, payload PushPayload) (int, int) {
	return p.SendTo(ctx, p.Store.All(), payload)
}

func endpointHost(endpoint string) string {
	if u, err := url.Parse(endpoint); err == nil {
		return u.Host
	}
	return "?"
}

// scrubErr keeps the endpoint's secret path out of logs (net/http errors
// quote the URL).
func scrubErr(err error, endpoint string) string {
	return strings.ReplaceAll(err.Error(), endpoint, endpointHost(endpoint))
}

// ---- HTTP endpoints ----

func (h *handler) pushAuth(w http.ResponseWriter, r *http.Request, post bool) (Claims, bool) {
	noStore(w)
	if h.Push == nil {
		http.NotFound(w, r)
		return Claims{}, false
	}
	c, ok := h.session(r)
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
		return Claims{}, false
	}
	if post && !h.originOK(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return Claims{}, false
	}
	return c, true
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxPushBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return false
	}
	return true
}

func (h *handler) pushInfo(w http.ResponseWriter, r *http.Request) {
	c, ok := h.pushAuth(w, r, false)
	if !ok {
		return
	}
	type dev struct {
		ID      string    `json:"id"`
		Label   string    `json:"label"`
		Created time.Time `json:"created"`
	}
	devs := []dev{}
	for _, s := range h.Push.Store.ForUser(c.User) {
		devs = append(devs, dev{endpointID(s.Endpoint), s.Label, s.Created})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"publicKey": h.Push.Keys.Public, "subscribed": devs})
}

func (h *handler) pushSubscribe(w http.ResponseWriter, r *http.Request) {
	c, ok := h.pushAuth(w, r, true)
	if !ok {
		return
	}
	var req struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
		Label string `json:"label"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	p, a, err := validateSubscription(req.Endpoint, req.Keys.P256dh, req.Keys.Auth)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	label := cleanLabel(req.Label)
	err = h.Push.Store.Add(Subscription{
		Endpoint: req.Endpoint, P256dh: p, Auth: a, User: c.User, Label: label, Created: h.now().UTC(),
	})
	switch {
	case errors.Is(err, ErrTooManySubscriptions):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		h.Logger.Error("push: saving subscription", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func cleanLabel(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r >= 0x20 && r != 0x7f {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if r := []rune(out); len(r) > 64 {
		out = string(r[:64])
	}
	return out
}

func (h *handler) pushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	c, ok := h.pushAuth(w, r, true)
	if !ok {
		return
	}
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if _, err := h.Push.Store.Remove(req.Endpoint, c.User); err != nil {
		h.Logger.Error("push: removing subscription", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) pushTest(w http.ResponseWriter, r *http.Request) {
	c, ok := h.pushAuth(w, r, true)
	if !ok {
		return
	}
	sent, failed := h.Push.SendTo(r.Context(), h.Push.Store.ForUser(c.User), PushPayload{
		Title: "Claude Harness", Body: "Notifications are working.", Tag: "harness/test",
	})
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{"sent": sent, "failed": failed})
}
