package journal

// RetainedSnapshots counts complete checkpoints or before/after pairs.
const RetainedSnapshots = 100

type FileMutation struct {
	Op      string `json:"op"`
	Path    string `json:"path"`
	Size    *int64 `json:"size,omitempty"`
	Redline *bool  `json:"redline,omitempty"`
	Edits   *int   `json:"edits,omitempty"`
	Action  string `json:"action,omitempty"`
}

type TextDelta struct {
	Text string `json:"text"`
}
