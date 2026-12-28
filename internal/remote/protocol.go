package remote

import "time"

const (
	PairTTL           = 10 * time.Minute
	SessionTTL        = 24 * time.Hour
	MaxMessageBytes   = 2 << 20
	MaxCommandBytes   = 64 << 10
	MaxFileBytes      = 64 << 10
	MaxOutputBytes    = 16 << 10
	DefaultExecWait   = 15
	DefaultTimeoutSec = 3600
	MaxTimeoutSec     = 86400
)

const (
	MethodExecStart = "exec_start"
	MethodTask      = "task"
	MethodRead      = "read"
	MethodWrite     = "write"
)

type Pair struct {
	Code      string    `json:"code"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type NodeInfo struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Hostname    string    `json:"hostname"`
	OS          string    `json:"os"`
	Arch        string    `json:"arch"`
	Username    string    `json:"username"`
	Version     string    `json:"version"`
	Confirm     bool      `json:"confirm"`
	Online      bool      `json:"online"`
	ConnectedAt time.Time `json:"connectedAt,omitempty"`
	LastSeen    time.Time `json:"lastSeen,omitempty"`
}

type ExchangeRequest struct {
	Code string `json:"code"`
}

type ExchangeResponse struct {
	NodeID    string    `json:"nodeId"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type Message struct {
	Type    string `json:"type"`
	ID      string `json:"id,omitempty"`
	Method  string `json:"method,omitempty"`
	Payload any    `json:"payload,omitempty"`
	Error   string `json:"error,omitempty"`
}

type ExecRequest struct {
	Command        string `json:"command"`
	Cwd            string `json:"cwd,omitempty"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty"`
}

type TaskRequest struct {
	TaskID      string `json:"taskId"`
	Action      string `json:"action,omitempty"`
	WaitSeconds int    `json:"waitSeconds,omitempty"`
}

type TaskSnapshot struct {
	TaskID          string     `json:"taskId"`
	Command         string     `json:"command"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"createdAt"`
	FinishedAt      *time.Time `json:"finishedAt,omitempty"`
	ExitCode        *int       `json:"exitCode,omitempty"`
	Stdout          string     `json:"stdout"`
	Stderr          string     `json:"stderr"`
	OutputTruncated bool       `json:"outputTruncated"`
	Error           string     `json:"error,omitempty"`
}

type ReadRequest struct {
	Path string `json:"path"`
}

type ReadResult struct {
	Path      string `json:"path"`
	Content   string `json:"content"`
	Encoding  string `json:"encoding"`
	Size      int64  `json:"size"`
	Truncated bool   `json:"truncated"`
}

type WriteRequest struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Append  bool   `json:"append,omitempty"`
}

type WriteResult struct {
	Path  string `json:"path"`
	Bytes int    `json:"bytes"`
}
