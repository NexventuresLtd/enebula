package audit

import (
	"context"

	"github.com/google/uuid"

	"github.com/enebula/charge/internal/db"
)

type actorKey struct{}

// WithActor returns ctx carrying the authenticated staff member behind a
// request, for the services that audit their writes with Record. The HTTP
// layer sets it on write routes, after authentication.
func WithActor(ctx context.Context, actor uuid.UUID) context.Context {
	return context.WithValue(ctx, actorKey{}, actor)
}

// ActorFrom returns the actor set by WithActor; false when there is none (or
// it is the nil id).
func ActorFrom(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(actorKey{}).(uuid.UUID)
	return id, ok && id != uuid.Nil
}

// Record writes an audit row (see Write) for the actor carried by ctx, on q
// (the transaction of the change). A context without an actor records
// nothing: those writes come from the system itself (the seed, internal
// callers), not from a person.
func Record(ctx context.Context, q db.Querier, action, target string, detail any) error {
	actor, ok := ActorFrom(ctx)
	if !ok {
		return nil
	}
	return Write(ctx, q, actor, action, target, detail)
}
