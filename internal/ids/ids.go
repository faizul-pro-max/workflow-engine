package ids

import "github.com/google/uuid"

const (
	PrefixInstance = "inst"
	PrefixVote     = "vote"
	PrefixEvent    = "evt" // audit event_id
	PrefixMessage  = "msg" // outbox message_id
)

// New returns "<prefix>_<uuidv7>", lexically time-ordered.
func New(prefix string) string { return prefix + "_" + uuid.Must(uuid.NewV7()).String() }
