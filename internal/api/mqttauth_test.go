package api

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jjkroell/ridgeline/internal/store"
)

const testAudience = "mqtt2.ve7kod.ca"

// newMQTTAuthEnv brings up a server with observer auth configured, mirroring
// what the JWT broker talks to.
func newMQTTAuthEnv(t *testing.T) (string, func()) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	srv.SetMQTTAuth(MQTTAuthConfig{
		Audience:         testAudience,
		ExtraAudiences:   []string{"mqtt2.meshbc.ca"},
		ConsumerUsername: "ridgelined",
		ConsumerPassword: "consumer-secret",
		Subscribers: []MQTTSubscriber{
			{Username: "site-all", Password: "site-secret", Topics: []string{"meshcore/#"}},
			{Username: "site-ycd", Password: "ycd-secret", Topics: []string{"meshcore/YCD/#"}},
			{Username: "tdoa-collector", Password: "collector-secret", Topics: []string{"tdoa/#"}},
		},
		Publishers: []MQTTPublisher{
			{Username: "rx1", Password: "rx1-secret", Topics: []string{"tdoa/rx1/#"}},
		},
	})
	ts := httptest.NewServer(srv.Handler())
	return ts.URL, func() { ts.Close(); st.Close() }
}

// post speaks mosquitto-go-auth's json params mode and decodes its json
// response mode: a 2XX plus {Ok, Error}, where BOTH must be satisfied.
func post(t *testing.T, base, path string, body any) (int, mqttAuthReply) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, err := http.Post(base+path, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("post %s: %v", path, err)
	}
	defer resp.Body.Close()
	var out mqttAuthReply
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func observerToken(t *testing.T, priv ed25519.PrivateKey, pubHex, aud string, exp time.Time) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"Ed25519","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(
		`{"publicKey":"` + pubHex + `","aud":"` + aud +
			`","iat":` + strconv.FormatInt(time.Now().Add(-time.Minute).Unix(), 10) +
			`,"exp":` + strconv.FormatInt(exp.Unix(), 10) + `}`))
	sig := ed25519.Sign(priv, []byte(header+"."+payload))
	return header + "." + payload + "." + strings.ToUpper(hex.EncodeToString(sig))
}

func newObserver(t *testing.T) (pubHex string, priv ed25519.PrivateKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	return strings.ToUpper(hex.EncodeToString(pub)), priv
}

func TestMQTTAuthUser(t *testing.T) {
	base, done := newMQTTAuthEnv(t)
	defer done()

	pubHex, priv := newObserver(t)
	user := "v1_" + pubHex
	valid := observerToken(t, priv, pubHex, testAudience, time.Now().Add(24*time.Hour))

	t.Run("valid observer is allowed", func(t *testing.T) {
		code, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": user, "password": valid, "clientid": "obs-1",
		})
		if code != http.StatusOK || !reply.Ok {
			t.Fatalf("got status=%d ok=%v err=%q, want 200/true", code, reply.Ok, reply.Error)
		}
	})

	t.Run("denials are 200 with Ok=false so the reason reaches the broker log", func(t *testing.T) {
		code, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": user, "password": "garbage", "clientid": "obs-1",
		})
		if code != http.StatusOK {
			t.Fatalf("status = %d, want 200", code)
		}
		if reply.Ok {
			t.Fatal("Ok = true for a garbage token, want false")
		}
		if reply.Error == "" {
			t.Error("Error is empty; the denial reason should be reported")
		}
	})

	t.Run("token for the extra audience is allowed", func(t *testing.T) {
		alt := observerToken(t, priv, pubHex, "mqtt2.meshbc.ca", time.Now().Add(24*time.Hour))
		if code, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": user, "password": alt, "clientid": "obs-1",
		}); code != http.StatusOK || !reply.Ok {
			t.Fatalf("got status=%d ok=%v err=%q, want 200/true", code, reply.Ok, reply.Error)
		}
	})

	t.Run("token for another broker is refused", func(t *testing.T) {
		other := observerToken(t, priv, pubHex, "mqtt-us-v1.letsmesh.net", time.Now().Add(24*time.Hour))
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": user, "password": other, "clientid": "obs-1",
		}); reply.Ok {
			t.Fatal("Ok = true for a token minted for another audience")
		}
	})

	t.Run("cannot connect as another observer", func(t *testing.T) {
		otherHex, _ := newObserver(t)
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "v1_" + otherHex, "password": valid, "clientid": "obs-1",
		}); reply.Ok {
			t.Fatal("Ok = true when the username named a different observer")
		}
	})

	t.Run("downstream subscriber authenticates by password", func(t *testing.T) {
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "site-all", "password": "site-secret", "clientid": "site-1",
		}); !reply.Ok {
			t.Fatalf("subscriber rejected: %q", reply.Error)
		}
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "site-all", "password": "ycd-secret", "clientid": "site-1",
		}); reply.Ok {
			t.Fatal("Ok = true for a subscriber presenting another subscriber's password")
		}
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "site-nope", "password": "site-secret", "clientid": "site-1",
		}); reply.Ok {
			t.Fatal("Ok = true for an unknown subscriber name")
		}
	})

	t.Run("publisher authenticates by password", func(t *testing.T) {
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "rx1", "password": "rx1-secret", "clientid": "tdoa-rx1",
		}); !reply.Ok {
			t.Fatalf("publisher rejected: %q", reply.Error)
		}
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "rx1", "password": "site-secret", "clientid": "tdoa-rx1",
		}); reply.Ok {
			t.Fatal("Ok = true for a publisher presenting a subscriber's password")
		}
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "rx2", "password": "rx1-secret", "clientid": "tdoa-rx2",
		}); reply.Ok {
			t.Fatal("Ok = true for an unknown publisher name")
		}
	})

	t.Run("ingest consumer authenticates by password", func(t *testing.T) {
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "ridgelined", "password": "consumer-secret", "clientid": "ridgelined",
		}); !reply.Ok {
			t.Fatalf("consumer rejected: %q", reply.Error)
		}
		if _, reply := post(t, base, "/api/mqtt-auth/user", map[string]any{
			"username": "ridgelined", "password": "wrong", "clientid": "ridgelined",
		}); reply.Ok {
			t.Fatal("Ok = true for the consumer with a wrong password")
		}
	})
}

func TestMQTTAuthACL(t *testing.T) {
	base, done := newMQTTAuthEnv(t)
	defer done()

	pubHex, _ := newObserver(t)
	otherHex, _ := newObserver(t)
	user := "v1_" + pubHex

	cases := []struct {
		name  string
		user  string
		topic string
		acc   int
		want  bool
	}{
		{"publish to own packets topic", user, "meshcore/YVR/" + pubHex + "/packets", mosqACLWrite, true},
		{"publish to own status topic", user, "meshcore/YVR/" + pubHex + "/status", mosqACLWrite, true},
		{"publish under another observer", user, "meshcore/YVR/" + otherHex + "/packets", mosqACLWrite, false},
		{"publish to a wildcard identity", user, "meshcore/YVR/+/packets", mosqACLWrite, false},
		{"subscribe to everything", user, "meshcore/#", mosqACLSubscribe, false},
		{"read another observer", user, "meshcore/YVR/" + otherHex + "/packets", mosqACLRead, false},
		{"consumer subscribes across observers", "ridgelined", "meshcore/+/+/packets", mosqACLSubscribe, true},

		// Downstream subscribers: read anywhere inside their scope, publish
		// nowhere at all.
		{"subscriber subscribes to its whole scope", "site-all", "meshcore/#", mosqACLSubscribe, true},
		{"subscriber subscribes with wildcards inside scope", "site-all", "meshcore/+/+/packets", mosqACLSubscribe, true},
		{"subscriber reads a packet topic", "site-all", "meshcore/YVR/" + pubHex + "/packets", mosqACLRead, true},
		{"subscriber cannot publish in its own scope", "site-all", "meshcore/YVR/" + pubHex + "/packets", mosqACLWrite, false},
		{"region-scoped subscriber reads its region", "site-ycd", "meshcore/YCD/" + pubHex + "/packets", mosqACLRead, true},
		{"region-scoped subscriber cannot read another region", "site-ycd", "meshcore/YVR/" + pubHex + "/packets", mosqACLRead, false},
		{"region-scoped subscriber cannot widen via a wildcard", "site-ycd", "meshcore/+/+/packets", mosqACLSubscribe, false},
		{"subscriber cannot read broker internals", "site-all", "$SYS/broker/clients/total", mosqACLRead, false},

		// Publishers: write inside their own subtree, nothing else -- above all
		// never into the observer feed ridgelined stores.
		{"publisher publishes its packets", "rx1", "tdoa/rx1/packets", mosqACLWrite, true},
		{"publisher publishes its status", "rx1", "tdoa/rx1/status", mosqACLWrite, true},
		{"publisher cannot publish as another receiver", "rx1", "tdoa/rx2/packets", mosqACLWrite, false},
		{"publisher cannot forge an observation", "rx1", "meshcore/YVR/" + pubHex + "/packets", mosqACLWrite, false},
		{"publisher cannot read its own topic", "rx1", "tdoa/rx1/packets", mosqACLRead, false},
		{"publisher cannot subscribe", "rx1", "tdoa/#", mosqACLSubscribe, false},
		{"publisher cannot read the observer feed", "rx1", "meshcore/#", mosqACLSubscribe, false},

		// The TDOA feed is private: only the collector reads it.
		{"collector subscribes to the TDOA feed", "tdoa-collector", "tdoa/#", mosqACLSubscribe, true},
		{"collector reads a receiver's packets", "tdoa-collector", "tdoa/rx1/packets", mosqACLRead, true},
		{"collector cannot publish", "tdoa-collector", "tdoa/rx1/packets", mosqACLWrite, false},
		{"collector cannot read the observer feed", "tdoa-collector", "meshcore/YVR/" + pubHex + "/packets", mosqACLRead, false},
		{"full-feed subscriber cannot see TDOA", "site-all", "tdoa/#", mosqACLSubscribe, false},
		{"full-feed subscriber cannot read a receiver", "site-all", "tdoa/rx1/status", mosqACLRead, false},
		{"region subscriber cannot see TDOA", "site-ycd", "tdoa/rx1/status", mosqACLRead, false},
		{"observer cannot read TDOA", user, "tdoa/rx1/status", mosqACLRead, false},
		{"observer cannot publish into TDOA", user, "tdoa/rx1/packets", mosqACLWrite, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, reply := post(t, base, "/api/mqtt-auth/acl", map[string]any{
				"username": tc.user, "clientid": "c", "topic": tc.topic, "acc": tc.acc,
			})
			if reply.Ok != tc.want {
				t.Fatalf("Ok = %v, want %v (err=%q)", reply.Ok, tc.want, reply.Error)
			}
		})
	}
}

func TestMQTTAuthSuperuser(t *testing.T) {
	base, done := newMQTTAuthEnv(t)
	defer done()

	pubHex, _ := newObserver(t)
	if _, reply := post(t, base, "/api/mqtt-auth/superuser", map[string]any{
		"username": "ridgelined",
	}); !reply.Ok {
		t.Error("consumer should be superuser so it can subscribe across observers")
	}
	if _, reply := post(t, base, "/api/mqtt-auth/superuser", map[string]any{
		"username": "v1_" + pubHex,
	}); reply.Ok {
		t.Error("an observer must never be a superuser")
	}
	// Superuser bypasses the ACL check, which is the only thing stopping a
	// subscriber from publishing.
	if _, reply := post(t, base, "/api/mqtt-auth/superuser", map[string]any{
		"username": "site-all",
	}); reply.Ok {
		t.Error("a downstream subscriber must never be a superuser")
	}
}

// Deployments running only the anonymous broker must not expose these at all.
func TestMQTTAuthDisabledWithoutAudience(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	srv := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)), "test", "")
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	for _, path := range []string{"/api/mqtt-auth/user", "/api/mqtt-auth/superuser", "/api/mqtt-auth/acl"} {
		code, _ := post(t, ts.URL, path, map[string]any{"username": "x"})
		if code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404 when no audience is configured", path, code)
		}
	}
}
