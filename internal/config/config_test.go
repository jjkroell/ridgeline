package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The shipped example is the thing people copy; if it drifts out of sync with
// the struct it is worse than no example at all.
func TestLoadExampleConfig(t *testing.T) {
	example := filepath.Join("..", "..", "config.example.json")
	// Copied unedited, the example must refuse to start: its CHANGE_ME broker
	// passwords are published, and the consumer is a broker superuser.
	if _, err := Load(example); err == nil || !strings.Contains(err.Error(), "CHANGE_ME") {
		t.Fatalf("unedited config.example.json should be refused for its placeholders, got %v", err)
	}
	raw, err := os.ReadFile(example)
	if err != nil {
		t.Fatal(err)
	}
	edited := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(edited, []byte(strings.ReplaceAll(string(raw), "CHANGE_ME", "dummy-test-secret")), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(edited)
	if err != nil {
		t.Fatalf("loading config.example.json with its placeholders filled: %v", err)
	}

	if cfg.MQTT.Broker == "" {
		t.Error("primary broker is empty")
	}
	if len(cfg.ExtraBrokers) != 1 {
		t.Fatalf("ExtraBrokers = %d, want 1", len(cfg.ExtraBrokers))
	}
	if cfg.MQTTAuth.Audience == "" {
		t.Error("mqttAuth.audience is empty, so observer auth would be disabled")
	}
	// The consumer login is checked against mqttAuth by the broker, so the two
	// halves of the example must agree or a copy-paste deploy fails to ingest.
	if cfg.ExtraBrokers[0].Username != cfg.MQTTAuth.ConsumerUsername ||
		cfg.ExtraBrokers[0].Password != cfg.MQTTAuth.ConsumerPassword {
		t.Error("extraBrokers[0] credentials do not match mqttAuth consumer credentials")
	}
}

func TestExtraBrokerDefaults(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := `{
	  "mqtt": {"broker": "tcp://a:1883", "clientID": "ridgelined", "topics": ["meshcore/+/+/packets"]},
	  "extraBrokers": [{"broker": "tcp://b:1883"}, {"broker": "tcp://c:1883"}]
	}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}

	// Distinct client IDs matter: two clients sharing one on a broker evict each
	// other in a reconnect loop.
	seen := map[string]bool{cfg.MQTT.ClientID: true}
	for i, b := range cfg.ExtraBrokers {
		if b.ClientID == "" {
			t.Errorf("extraBrokers[%d]: ClientID not defaulted", i)
		}
		if seen[b.ClientID] {
			t.Errorf("extraBrokers[%d]: duplicate ClientID %q", i, b.ClientID)
		}
		seen[b.ClientID] = true
		if len(b.Topics) == 0 {
			t.Errorf("extraBrokers[%d]: topics not inherited from the primary", i)
		}
	}
}

func TestSubscriberDefaultsAndValidation(t *testing.T) {
	write := func(t *testing.T, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		return path
	}
	const consumer = `"consumerUsername": "ridgelined", "consumerPassword": "s3cret"`

	t.Run("topics default to the whole feed", func(t *testing.T) {
		cfg, err := Load(write(t, `{"mqttAuth": {"audience": "a", `+consumer+`,
		  "subscribers": [{"username": "site", "password": "pw"}]}}`))
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		got := cfg.MQTTAuth.Subscribers[0].Topics
		if len(got) != 1 || got[0] != "meshcore/#" {
			t.Errorf("Topics = %v, want [meshcore/#]", got)
		}
	})

	// Each of these would produce a broker with an ambiguous or wide-open
	// account, so loading must fail rather than start and serve it.
	rejected := map[string]string{
		"no password":        `{"username": "site"}`,
		"empty username":     `{"password": "pw"}`,
		"observer prefix":    `{"username": "v1_ABCD", "password": "pw"}`,
		"consumer collision": `{"username": "ridgelined", "password": "pw"}`,
	}
	for name, sub := range rejected {
		t.Run(name+" is refused", func(t *testing.T) {
			if _, err := Load(write(t, `{"mqttAuth": {"audience": "a", `+consumer+`,
			  "subscribers": [`+sub+`]}}`)); err == nil {
				t.Fatal("Load succeeded, want an error")
			}
		})
	}

	t.Run("duplicate usernames are refused", func(t *testing.T) {
		if _, err := Load(write(t, `{"mqttAuth": {"audience": "a", `+consumer+`,
		  "subscribers": [{"username": "site", "password": "a"}, {"username": "site", "password": "b"}]}}`)); err == nil {
			t.Fatal("Load succeeded, want an error")
		}
	})
}

func TestPublisherDefaultsAndValidation(t *testing.T) {
	write := func(t *testing.T, body string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "config.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		return path
	}
	const head = `{"mqttAuth": {"audience": "a", "consumerUsername": "ridgelined", "consumerPassword": "s3cret",
	  "subscribers": [{"username": "site", "password": "pw"}], "publishers": [`

	t.Run("topics default to the publisher's own tdoa subtree", func(t *testing.T) {
		cfg, err := Load(write(t, head+`{"username": "rx1", "password": "pw1"}]}}`))
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		got := cfg.MQTTAuth.Publishers[0].Topics
		if len(got) != 1 || got[0] != "tdoa/rx1/#" {
			t.Errorf("Topics = %v, want [tdoa/rx1/#]", got)
		}
	})

	t.Run("an explicit topic outside the feed is kept", func(t *testing.T) {
		cfg, err := Load(write(t, head+`{"username": "rx1", "password": "pw1", "topics": ["lab/rx1/#"]}]}}`))
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if got := cfg.MQTTAuth.Publishers[0].Topics; len(got) != 1 || got[0] != "lab/rx1/#" {
			t.Errorf("Topics = %v, want [lab/rx1/#]", got)
		}
	})

	rejected := map[string]string{
		"no password":               `{"username": "rx1"}`,
		"placeholder password":      `{"username": "rx1", "password": "CHANGE_ME"}`,
		"empty username":            `{"password": "pw"}`,
		"slash in username":         `{"username": "rx/1", "password": "pw"}`,
		"wildcard in username":      `{"username": "rx+", "password": "pw"}`,
		"observer prefix":           `{"username": "v1_ABCD", "password": "pw"}`,
		"consumer collision":        `{"username": "ridgelined", "password": "pw"}`,
		"subscriber collision":      `{"username": "site", "password": "pw"}`,
		"observer feed topic":       `{"username": "rx1", "password": "pw", "topics": ["meshcore/YVR/#"]}`,
		"observer feed, other case": `{"username": "rx1", "password": "pw", "topics": ["MeshCore/#"]}`,
		"wildcard first level":      `{"username": "rx1", "password": "pw", "topics": ["+/rx1/#"]}`,
		"everything":                `{"username": "rx1", "password": "pw", "topics": ["#"]}`,
		"broker internals":          `{"username": "rx1", "password": "pw", "topics": ["$SYS/#"]}`,
		"empty topic":               `{"username": "rx1", "password": "pw", "topics": [""]}`,
	}
	for name, pub := range rejected {
		t.Run(name+" is refused", func(t *testing.T) {
			if _, err := Load(write(t, head+pub+`]}}`)); err == nil {
				t.Fatal("Load succeeded, want an error")
			}
		})
	}

	t.Run("duplicate publishers are refused", func(t *testing.T) {
		if _, err := Load(write(t, head+`{"username": "rx1", "password": "a"}, {"username": "rx1", "password": "b"}]}}`)); err == nil {
			t.Fatal("Load succeeded, want an error")
		}
	})
}

// Placeholder or empty broker secrets are refused once observer auth is on.
func TestPlaceholderBrokerSecretsRefused(t *testing.T) {
	for name, body := range map[string]string{
		"consumer placeholder":   `{"mqttAuth": {"audience": "a", "consumerUsername": "c", "consumerPassword": "CHANGE_ME-consumer"}}`,
		"consumer empty":         `{"mqttAuth": {"audience": "a", "consumerUsername": "c", "consumerPassword": ""}}`,
		"subscriber placeholder": `{"mqttAuth": {"audience": "a", "consumerUsername": "c", "consumerPassword": "real", "subscribers": [{"username": "s", "password": "change_me"}]}}`,
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		os.WriteFile(path, []byte(body), 0o600)
		if _, err := Load(path); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// "tag@sha" pins a firmware tag to its vetted commit; bare tags still load.
func TestFirmwareTagPins(t *testing.T) {
	sha := strings.Repeat("ab", 20)
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"firmware": {"tags": ["companion-v1.2@`+strings.ToUpper(sha)+`", "repeater-v1.2"]}}`), 0o600)
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Firmware.Tags; len(got) != 2 || got[0] != "companion-v1.2" || got[1] != "repeater-v1.2" {
		t.Errorf("Tags = %v, want bare names", got)
	}
	if cfg.Firmware.TagCommits["companion-v1.2"] != sha || cfg.Firmware.TagCommits["repeater-v1.2"] != "" {
		t.Errorf("TagCommits = %v", cfg.Firmware.TagCommits)
	}
	os.WriteFile(path, []byte(`{"firmware": {"tags": ["v1@abc123"]}}`), 0o600)
	if _, err := Load(path); err == nil {
		t.Error("a short commit id was accepted as a pin")
	}
}
