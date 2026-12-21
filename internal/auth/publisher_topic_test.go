package auth

import "testing"

func TestAuthorizePublisherTopic(t *testing.T) {
	allowed := []string{"tdoa/rx1/#"}

	cases := []struct {
		name    string
		allowed []string
		topic   string
		write   bool
		want    bool
	}{
		{"publish inside its own subtree", allowed, "tdoa/rx1/packets", true, true},
		{"publish deeper inside its subtree", allowed, "tdoa/rx1/status", true, true},
		{"publish under another receiver", allowed, "tdoa/rx2/packets", true, false},
		{"publish to the bare prefix only", allowed, "tdoa", true, false},
		{"read its own subtree", allowed, "tdoa/rx1/packets", false, false},
		{"empty topic", allowed, "", true, false},
		{"wildcard in a published topic", allowed, "tdoa/rx1/+", true, false},
		{"multi-level wildcard in a published topic", allowed, "tdoa/rx1/#", true, false},
		{"broker internals", []string{"#"}, "$SYS/broker/clients/total", true, false},
		// Even a filter that wrongly covers the observer feed must not let a
		// publisher forge observations; config.Load refuses it too.
		{"observer feed with a matching filter", []string{"meshcore/#"}, "meshcore/YVR/ABCD/packets", true, false},
		{"observer feed in another case", []string{"#"}, "MeshCore/YVR/ABCD/packets", true, false},
		{"observer feed through a wide-open filter", []string{"#"}, "meshcore/YVR/ABCD/packets", true, false},
		{"no filters grant nothing", nil, "tdoa/rx1/packets", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AuthorizePublisherTopic(tc.allowed, tc.topic, tc.write); got != tc.want {
				t.Fatalf("AuthorizePublisherTopic(%v, %q, write=%v) = %v, want %v", tc.allowed, tc.topic, tc.write, got, tc.want)
			}
		})
	}
}

func TestIsObserverFeedTopic(t *testing.T) {
	for topic, want := range map[string]bool{
		"meshcore/#":         true,
		"meshcore":           true,
		"MESHCORE/YVR/x":     true,
		"+/YVR/#":            true,
		"#":                  true,
		"tdoa/rx1/#":         false,
		"meshcorex/rx1/#":    false,
		"tdoa/meshcore/rx/#": false,
	} {
		if got := IsObserverFeedTopic(topic); got != want {
			t.Errorf("IsObserverFeedTopic(%q) = %v, want %v", topic, got, want)
		}
	}
}
