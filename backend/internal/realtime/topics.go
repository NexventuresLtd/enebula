package realtime

import (
	"strings"

	"github.com/google/uuid"
)

// Topic kinds (R85). A topic is "<kind>:<uuid>".
const (
	KindUser    = "user"
	KindSession = "session"
	KindStation = "station"
)

// Event types sent to subscribers (R85), and the protocol's own frames.
const (
	TypeSessionUpdated  = "session.updated"
	TypePaymentUpdated  = "payment.updated"
	TypeConnectorStatus = "connector.status"

	typeError        = "error"
	typeSubscribed   = "subscribed"
	typeUnsubscribed = "unsubscribed"
)

// Error codes of {"type":"error"} frames. They never echo what the client
// sent beyond the topic it named.
const (
	codeForbiddenTopic = "forbidden_topic"
	codeTooManySubs    = "too_many_subscriptions"
	codeBadRequest     = "bad_request"
	codeRateLimited    = "rate_limited"
	codeInternal       = "internal_error"
)

// Topic is a parsed topic.
type Topic struct {
	Kind string
	ID   uuid.UUID
}

// String is the topic's canonical name (lower-case uuid).
func (t Topic) String() string { return t.Kind + ":" + t.ID.String() }

// maxTopicLen bounds what ParseTopic looks at: "session:" plus a uuid.
const maxTopicLen = len("session:") + 36

// ParseTopic parses "<kind>:<uuid>" for the three known kinds. Anything else
// (another kind, a malformed id, braces or urn forms) is not a topic.
func ParseTopic(s string) (Topic, bool) {
	if len(s) > maxTopicLen {
		return Topic{}, false
	}
	kind, rest, ok := strings.Cut(s, ":")
	if !ok || len(rest) != 36 {
		return Topic{}, false
	}
	switch kind {
	case KindUser, KindSession, KindStation:
	default:
		return Topic{}, false
	}
	id, err := uuid.Parse(rest)
	if err != nil || id == uuid.Nil {
		return Topic{}, false
	}
	return Topic{Kind: kind, ID: id}, true
}

// UserTopic is "user:<id>": the user's own payments.
func UserTopic(id uuid.UUID) string { return Topic{KindUser, id}.String() }

// SessionTopic is "session:<id>": one charging session.
func SessionTopic(id uuid.UUID) string { return Topic{KindSession, id}.String() }

// StationTopic is "station:<id>": a station's public connector statuses.
func StationTopic(id uuid.UUID) string { return Topic{KindStation, id}.String() }

// Grant is what a subscriber may receive on a topic.
type Grant int

// The grants. GrantLimited receives an event's limited form (for example a
// session without its owner's wallet balance), or nothing when it has none.
const (
	GrantNone Grant = iota
	GrantLimited
	GrantFull
)
