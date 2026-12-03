package services

import "context"

// ownerCtx is the context the session funnel hands a request of userID at the
// stored session version a fresh test account carries.
func ownerCtx(userID uint) context.Context {
	return WithOwnerSession(context.Background(), userID, 1)
}
