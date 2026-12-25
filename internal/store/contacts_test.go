package store

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestControlStore_ContactsLifecycleAndBidirectionalShareDeletion(t *testing.T) {
	cs, err := NewControlStore(t.TempDir())
	require.NoError(t, err)
	defer cs.Close()

	alice := &UserRecord{Username: "alice", PasswordHash: "x", DisplayName: "Alice", Role: "admin"}
	bob := &UserRecord{Username: "bob", PasswordHash: "x", DisplayName: "Bob", Role: "user"}
	carol := &UserRecord{Username: "carol", PasswordHash: "x", DisplayName: "Carol", Role: "user"}
	dave := &UserRecord{Username: "dave", PasswordHash: "x", DisplayName: "Dave", Role: "user", Disabled: true}
	require.NoError(t, cs.CreateUser(alice))
	require.NoError(t, cs.CreateUser(bob))
	require.NoError(t, cs.CreateUser(carol))
	require.NoError(t, cs.CreateUser(dave))

	// 1. Default zero contacts for both admin and non-admin.
	for _, uid := range []int64{alice.ID, bob.ID, carol.ID} {
		list, err := cs.ListAcceptedContacts(uid)
		require.NoError(t, err)
		require.Empty(t, list)
		reqs, err := cs.ListIncomingContactRequests(uid)
		require.NoError(t, err)
		require.Empty(t, reqs)
	}
	ok, err := cs.AreContacts(alice.ID, bob.ID)
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = cs.AreContacts(alice.ID, alice.ID)
	require.NoError(t, err)
	require.False(t, ok)

	// 2. Request -> incoming for target only, duplicate refreshes note as already_pending.
	outcome, reqRec, err := cs.UpsertContactRequest(bob.ID, alice.ID, "hi alice", 24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomePending, outcome)
	require.NotNil(t, reqRec)
	require.Equal(t, bob.ID, reqRec.UserID)
	require.Equal(t, "bob", reqRec.Username)
	require.Equal(t, "Bob", reqRec.DisplayName)
	require.Equal(t, "hi alice", reqRec.Note)

	aliceIncoming, err := cs.ListIncomingContactRequests(alice.ID)
	require.NoError(t, err)
	require.Len(t, aliceIncoming, 1)
	require.Equal(t, bob.ID, aliceIncoming[0].UserID)
	require.Equal(t, "hi alice", aliceIncoming[0].Note)

	bobIncoming, err := cs.ListIncomingContactRequests(bob.ID)
	require.NoError(t, err)
	require.Empty(t, bobIncoming)

	bobOutgoing, err := cs.ListOutgoingPendingContactTargets(bob.ID)
	require.NoError(t, err)
	require.Equal(t, []int64{alice.ID}, bobOutgoing)

	// Duplicate request refreshes note without returning pending again.
	outcome, _, err = cs.UpsertContactRequest(bob.ID, alice.ID, "updated note", 24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomeAlreadyPending, outcome)
	aliceIncoming, err = cs.ListIncomingContactRequests(alice.ID)
	require.NoError(t, err)
	require.Len(t, aliceIncoming, 1)
	require.Equal(t, "updated note", aliceIncoming[0].Note)

	// Requester cannot accept or reject their own outgoing request.
	accepted, err := cs.AcceptContactRequest(bob.ID, alice.ID)
	require.NoError(t, err)
	require.False(t, accepted)
	rejected, err := cs.RejectContactRequest(bob.ID, alice.ID)
	require.NoError(t, err)
	require.False(t, rejected)

	// 3. Reject + cooldown + expiry + reverse-direction override.
	rejected, err = cs.RejectContactRequest(alice.ID, bob.ID)
	require.NoError(t, err)
	require.True(t, rejected)

	// Within cooldown: Bob retrying gets cooldown and row stays rejected.
	outcome, _, err = cs.UpsertContactRequest(bob.ID, alice.ID, "retry during cooldown", time.Hour)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomeCooldown, outcome)
	aliceIncoming, err = cs.ListIncomingContactRequests(alice.ID)
	require.NoError(t, err)
	require.Empty(t, aliceIncoming)

	// After cooldown expires (simulated via tiny cooldown): Bob can re-request.
	time.Sleep(15 * time.Millisecond)
	outcome, reqRec, err = cs.UpsertContactRequest(bob.ID, alice.ID, "retry after cooldown", 5*time.Millisecond)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomePending, outcome)
	require.NotNil(t, reqRec)

	// Reject again, then verify Alice (the rejecter) can request Bob immediately without cooldown!
	rejected, err = cs.RejectContactRequest(alice.ID, bob.ID)
	require.NoError(t, err)
	require.True(t, rejected)
	outcome, reqRec, err = cs.UpsertContactRequest(alice.ID, bob.ID, "actually let's connect", 24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomePending, outcome)
	require.NotNil(t, reqRec)
	require.Equal(t, alice.ID, reqRec.UserID)

	// 4. Mutual request auto-accept: Bob requests Alice while Alice's request is pending.
	outcome, _, err = cs.UpsertContactRequest(bob.ID, alice.ID, "me too", 24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomeAutoAccepted, outcome)

	ok, err = cs.AreContacts(alice.ID, bob.ID)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = cs.AreContacts(bob.ID, alice.ID)
	require.NoError(t, err)
	require.True(t, ok)

	// Already contact outcome.
	outcome, _, err = cs.UpsertContactRequest(alice.ID, bob.ID, "again", 24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomeAlreadyContact, outcome)

	// 5. Explicit accept flow with Carol.
	outcome, _, err = cs.UpsertContactRequest(carol.ID, alice.ID, "hello", 24*time.Hour)
	require.NoError(t, err)
	require.Equal(t, ContactOutcomePending, outcome)
	accepted, err = cs.AcceptContactRequest(alice.ID, carol.ID)
	require.NoError(t, err)
	require.True(t, accepted)

	aliceContacts, err := cs.ListAcceptedContacts(alice.ID)
	require.NoError(t, err)
	require.Len(t, aliceContacts, 2)
	require.Equal(t, "bob", aliceContacts[0].Username)
	require.Equal(t, "carol", aliceContacts[1].Username)

	// Disabling Bob immediately hides him from AreContacts & ListAcceptedContacts.
	disabled := true
	_, err = cs.PatchUser(bob.ID, UserPatch{Disabled: &disabled})
	require.NoError(t, err)
	ok, err = cs.AreContacts(alice.ID, bob.ID)
	require.NoError(t, err)
	require.False(t, ok)
	aliceContacts, err = cs.ListAcceptedContacts(alice.ID)
	require.NoError(t, err)
	require.Len(t, aliceContacts, 1)
	require.Equal(t, "carol", aliceContacts[0].Username)

	// Re-enable Bob.
	disabled = false
	_, err = cs.PatchUser(bob.ID, UserPatch{Disabled: &disabled})
	require.NoError(t, err)
	ok, err = cs.AreContacts(alice.ID, bob.ID)
	require.NoError(t, err)
	require.True(t, ok)

	// 6. DeleteSharesBetweenUsers removes ONLY bidirectional A<->B shares, preserving A<->C shares.
	_, _, err = cs.UpsertThreadShare(alice.ID, "th-ab", bob.ID, SharePermissionView)
	require.NoError(t, err)
	_, _, err = cs.UpsertThreadShare(bob.ID, "th-ba", alice.ID, SharePermissionCollaborate)
	require.NoError(t, err)
	_, _, err = cs.UpsertThreadShare(alice.ID, "th-ac", carol.ID, SharePermissionView)
	require.NoError(t, err)
	_, _, err = cs.UpsertWorkspaceShare(alice.ID, "ws-ab", bob.ID, SharePermissionCollaborate, false, 1)
	require.NoError(t, err)
	_, _, err = cs.UpsertWorkspaceShare(bob.ID, "ws-ba", alice.ID, SharePermissionView, true, 2)
	require.NoError(t, err)
	_, _, err = cs.UpsertWorkspaceShare(alice.ID, "ws-ac", carol.ID, SharePermissionView, false, 3)
	require.NoError(t, err)

	thRevs, wsRevs, err := cs.DeleteSharesBetweenUsers(alice.ID, bob.ID)
	require.NoError(t, err)
	require.Len(t, thRevs, 2)
	require.Len(t, wsRevs, 2)

	remTh, err := cs.ListAllThreadShares()
	require.NoError(t, err)
	require.Len(t, remTh, 1)
	require.Equal(t, "th-ac", remTh[0].ThreadID)
	remWS, err := cs.ListAllWorkspaceShares()
	require.NoError(t, err)
	require.Len(t, remWS, 1)
	require.Equal(t, "ws-ac", remWS[0].WorkspaceID)

	// 7. RemoveContact deletes accepted row only.
	removed, err := cs.RemoveContact(alice.ID, bob.ID)
	require.NoError(t, err)
	require.True(t, removed)
	removedAgain, err := cs.RemoveContact(alice.ID, bob.ID)
	require.NoError(t, err)
	require.False(t, removedAgain)
	ok, err = cs.AreContacts(alice.ID, bob.ID)
	require.NoError(t, err)
	require.False(t, ok)

	// 8. FK ON DELETE CASCADE removes user_contacts when Carol is deleted.
	require.NoError(t, cs.DeleteMember(carol.ID))
	aliceContacts, err = cs.ListAcceptedContacts(alice.ID)
	require.NoError(t, err)
	require.Empty(t, aliceContacts)
}
