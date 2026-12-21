package auth

import "strings"

// AuthorizePublisherTopic reports whether a write-only publisher account whose
// configured filters are `allowed` may use `topic` for the given access.
//
// Publishers are the fourth account shape on the authenticated broker: devices
// that are not MeshCore observers -- the TDOA timing receivers, first -- and
// feed a stream ridgelined itself never ingests. They log in with a plain
// username/password and may only publish, only inside their own filters, and
// never under meshcore/: that subtree is the observer feed ridgelined stores,
// and a publisher writing there would be forging observations. config.Load
// already refuses such filters; the check is repeated here so a mistake in one
// place cannot open the feed on its own.
func AuthorizePublisherTopic(allowed []string, topic string, write bool) bool {
	if !write || topic == "" {
		return false // publish-only: no reads, no subscriptions
	}
	// A published topic is always concrete. $-topics belong to the broker.
	if strings.ContainsAny(topic, "+#") || strings.HasPrefix(topic, "$") {
		return false
	}
	if IsObserverFeedTopic(topic) {
		return false
	}
	for _, filter := range allowed {
		if TopicFilterCovers(filter, topic) {
			return true
		}
	}
	return false
}

// IsObserverFeedTopic reports whether a topic or filter reaches into the
// meshcore/ subtree that observers publish and ridgelined ingests. A filter
// whose first level is a wildcard reaches it too.
func IsObserverFeedTopic(topicOrFilter string) bool {
	first, _, _ := strings.Cut(topicOrFilter, "/")
	return strings.EqualFold(first, "meshcore") || first == "+" || first == "#"
}
