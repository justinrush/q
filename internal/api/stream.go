package api

// Event names on the daemon's server-sent event stream.

const (
	// EventSnapshot carries the full state and is sent once on connect.
	EventSnapshot = "snapshot"
	// EventMission carries a single changed mission.
	EventMission = "mission"
	// EventOperation carries a single changed operation.
	EventOperation = "operation"
	// EventDeleted reports that an entity is gone.
	EventDeleted = "deleted"
	// EventLimits carries every agent usage window currently exhausted.
	//
	// Limits are sent whole rather than one at a time because the set is tiny
	// and a frame that replaces it needs no reasoning about which entries the
	// client should have expired on its own.
	EventLimits = "limits"
	// EventJob reports progress of a long-running action such as a launch.
	EventJob = "job"
	// EventRemote carries the state of this daemon's pairing with another.
	EventRemote = "remote"
	// EventGitLab carries the whole MR board whenever an instance refreshes.
	EventGitLab = "gitlab"
	// EventNotification carries one notification added or seen, or the ids of
	// those acked away.
	EventNotification = "notification"
	// EventPing is a heartbeat, so a client can notice a socket that has died
	// without the far end telling it.
	EventPing = "ping"
)
