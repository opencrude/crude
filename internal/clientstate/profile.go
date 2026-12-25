package clientstate

import (
	"context"
	"database/sql"
	"errors"
)

// ProfileState is observation only. An epoch never grants takeover authority;
// the application must independently exclude a live owner before requesting it.
type ProfileState struct {
	Epoch    uint64
	Attached bool
}

func (s *Store) Profile(ctx context.Context, client string) (ProfileState, error) {
	if !validID(client) {
		return ProfileState{}, ErrInvalid
	}
	var state ProfileState
	err := s.db.QueryRowContext(ctx, "SELECT epoch, attached FROM client_profiles WHERE client_id = ?", client).Scan(&state.Epoch, &state.Attached)
	if errors.Is(err, sql.ErrNoRows) {
		return ProfileState{}, ErrNotFound
	}
	return state, err
}

// OpenProfile opens the store at path and attaches to client. The caller has
// already excluded another running owner of the profile, so it takes over an
// attachment that a crash left open.
func OpenProfile(ctx context.Context, path, client string) (*Store, Attachment, error) {
	store, err := Open(path)
	if err != nil {
		return nil, Attachment{}, err
	}
	attachment, err := store.Acquire(ctx, client, AcquireOptions{})
	if errors.Is(err, ErrAttached) {
		var state ProfileState
		if state, err = store.Profile(ctx, client); err == nil {
			attachment, err = store.Acquire(ctx, client, AcquireOptions{Takeover: true, ExpectedEpoch: state.Epoch})
		}
	}
	if err != nil {
		_ = store.Close()
		return nil, Attachment{}, err
	}
	return store, attachment, nil
}
