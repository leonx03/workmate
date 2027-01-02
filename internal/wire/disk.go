package wire

// What a server answers when its disk fails it, beside http.StatusInsufficientStorage for a full
// one. HTTP has no status for these. Who does not know them sees an error of the server.
const (
	StatusReadOnly  = 551 // the disk can only be read
	StatusDiskFails = 552 // the disk gives errors
)
