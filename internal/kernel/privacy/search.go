package privacy

import "context"

// Search never needs to reverse a mask. Keep this vault transient and block
// cloud submission when a configured detector is unavailable.
func (g *Guard) MaskSearch(ctx context.Context, text string) (string, error) {
	masked, _, err := g.callPasteGuardMask(ctx, NewThreadVault(), text)
	return masked, err
}
