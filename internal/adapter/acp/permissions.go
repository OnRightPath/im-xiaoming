package acp

func (t *turnTrack) autoApprove() bool {
	return t != nil && (t.req.AutoApprove || t.req.CurrentAutoApprove != nil && t.req.CurrentAutoApprove())
}
