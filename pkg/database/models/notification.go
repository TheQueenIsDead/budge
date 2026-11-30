package models

import (
	"encoding/json"
	"time"

	"github.com/TheQueenIsDead/budge/pkg/database/buckets"
)

// NotificationLevel is how much the reader should care.
type NotificationLevel string

const (
	NotificationError   NotificationLevel = "error"
	NotificationWarning NotificationLevel = "warning"
	NotificationInfo    NotificationLevel = "info"
)

// Accent maps a level onto the palette, so a notification is the same colour
// wherever it appears.
func (l NotificationLevel) Accent() string {
	switch l {
	case NotificationError:
		return "brick"
	case NotificationWarning:
		return "clay"
	default:
		return "slate"
	}
}

// Icon marks a level, so the list can be scanned without reading every line.
func (l NotificationLevel) Icon() string {
	switch l {
	case NotificationError:
		return "bi-exclamation-octagon"
	case NotificationWarning:
		return "bi-exclamation-triangle"
	default:
		return "bi-info-circle"
	}
}

// Notification is something worth telling the owner about after the fact.
//
// It exists because a toast does not: a toast needs somebody looking at a page
// when it fires, and the things most worth reporting - a scheduled sync failing
// at 3am - happen when nobody is. This survives until it is read.
type Notification struct {
	Id      string            `json:"id"`
	Level   NotificationLevel `json:"level"`
	Title   string            `json:"title"`
	Message string            `json:"message"`

	// Source names what raised it, so a run of failures from one place reads as
	// one problem rather than several.
	Source string `json:"source"`

	CreatedAt time.Time `json:"created_at"`

	// ReadAt is zero until the list has been opened.
	ReadAt time.Time `json:"read_at"`

	// Group is set on a failure that is expected to repeat, such as a
	// scheduled sync, and names what counts as the same failure. Another
	// failure in the same group is folded into this one rather than recorded
	// beside it, so a sync failing every hour overnight is one entry, not
	// eight. It is empty on a one-off, which never folds.
	Group string `json:"group,omitempty"`

	// Count is how many times the group has failed. Zero, as on anything
	// stored before failures were grouped, reads as once.
	Count int `json:"count,omitempty"`

	// LastAt is when the group last failed. CreatedAt stays the first.
	LastAt time.Time `json:"last_at"`

	// Occurrences are the most recent failures, oldest first, each with what
	// the upstream said at the time, which is not always the same thing.
	Occurrences []NotificationOccurrence `json:"occurrences,omitempty"`

	// ResolvedAt is set when a later run of the same job succeeded. A resolved
	// group is closed: the next failure starts a new one, so a recovery is not
	// rewritten as a failure that never went away.
	ResolvedAt time.Time `json:"resolved_at"`
}

// NotificationOccurrence is one failure folded into a group.
type NotificationOccurrence struct {
	At      time.Time `json:"at"`
	Message string    `json:"message"`
}

// notificationOccurrences caps how many failures a group remembers. The count
// carries on past it; the detail of the hundredth hourly failure overnight is
// no more use than the twentieth.
const notificationOccurrences = 20

func (n Notification) Key() []byte    { return []byte(n.Id) }
func (n Notification) Bucket() []byte { return buckets.NotificationBucket }

func (n *Notification) Value() ([]byte, error) { return json.Marshal(n) }

// Unread reports whether the notification still needs the owner's attention.
func (n Notification) Unread() bool { return n.ReadAt.IsZero() }

// NotificationGroup names the group a failure from source, under title, falls
// in. The title is what the job says went wrong, so the same job failing in a
// different way is a different problem. The message is left out: it often
// carries a request ID or a timestamp, and would never match twice.
func NotificationGroup(source, title string) string {
	return source + " / " + title
}

// Open reports whether the notification is a group still failing: one the
// next failure will fold into, and the next success will resolve.
func (n Notification) Open() bool { return n.Group != "" && !n.Resolved() }

// Resolved reports whether a later run succeeded.
func (n Notification) Resolved() bool { return !n.ResolvedAt.IsZero() }

// Times is how many times it happened, at least once.
func (n Notification) Times() int { return max(n.Count, 1) }

// LastSeen is when it last happened.
func (n Notification) LastSeen() time.Time {
	if n.LastAt.IsZero() {
		return n.CreatedAt
	}
	return n.LastAt
}

// Latest is when anything last happened to it, failing or recovering, which
// is where it belongs in a list read newest first.
func (n Notification) Latest() time.Time {
	if n.ResolvedAt.After(n.LastSeen()) {
		return n.ResolvedAt
	}
	return n.LastSeen()
}

// Recent lists the remembered failures newest first, to read down from the
// one just reported.
func (n Notification) Recent() []NotificationOccurrence {
	recent := make([]NotificationOccurrence, len(n.Occurrences))
	for i, occurrence := range n.Occurrences {
		recent[len(n.Occurrences)-1-i] = occurrence
	}
	return recent
}

// Recur folds another failure in the same group into this one. It is unread
// again: the owner may have seen the first failure and taken it for a blip,
// and that it is still failing is news. Being one entry, it still counts once
// on the badge.
func (n *Notification) Recur(again Notification) {
	if len(n.Occurrences) == 0 {
		// Nothing remembered yet, so what it already says was the first.
		n.Occurrences = []NotificationOccurrence{{At: n.CreatedAt, Message: n.Message}}
	}
	n.Count = n.Times() + 1
	n.LastAt = again.CreatedAt
	n.Level = again.Level
	n.Message = again.Message
	n.ReadAt = time.Time{}
	n.Occurrences = append(n.Occurrences, NotificationOccurrence{At: again.CreatedAt, Message: again.Message})
	if over := len(n.Occurrences) - notificationOccurrences; over > 0 {
		n.Occurrences = n.Occurrences[over:]
	}
}

// Accent is the level's colour until it has recovered. Then it is good news,
// and reads as such rather than as a red failure gone stale.
func (n Notification) Accent() string {
	if n.Resolved() {
		return "sage"
	}
	return n.Level.Accent()
}

// Icon is the level's mark, or a tick once recovered.
func (n Notification) Icon() string {
	if n.Resolved() {
		return "bi-check-circle"
	}
	return n.Level.Icon()
}

// NotificationLog records when each notification was last raised, by
// title, for those not to be raised again too soon. It is kept apart from
// the notifications, so dismissing one does not make it due again.
type NotificationLog struct {
	Raised map[string]time.Time
}

func (l NotificationLog) Key() []byte    { return []byte("notification-log") }
func (l NotificationLog) Bucket() []byte { return buckets.SettingsBucket }
