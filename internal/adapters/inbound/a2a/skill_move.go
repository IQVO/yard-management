package a2a

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
)

// destinationArgs is the destination of a move: a spot or door by code.
type destinationArgs struct {
	Kind string `json:"kind"`
	Code string `json:"code"`
}

// requestMoveArgs are the arguments of request_yard_move: the request_move
// arguments of the MCP surface under their camelCase names. The idempotency key
// is required and the three attribution fields are optional, like MCP.
type requestMoveArgs struct {
	IdempotencyKey string           `json:"idempotencyKey"`
	ProposalID     string           `json:"proposalId"`
	ApprovedBy     string           `json:"approvedBy"`
	AgentID        string           `json:"agentId"`
	TrailerID      string           `json:"trailerId"`
	To             *destinationArgs `json:"to"`
	Reason         string           `json:"reason"`
	PriorityBand   int              `json:"priorityBand"`
	DueBy          string           `json:"dueBy"`
}

// callArgKeys are the JSON names of the arguments that are not part of what a
// call means, so they stay out of its idempotency fingerprint.
var callArgKeys = []string{"idempotencyKey", "proposalId", "approvedBy", "agentId"}

// require answers a 400 naming every required argument that is absent or blank.
func (a requestMoveArgs) require() *problem {
	var missing []string
	if blank(a.TrailerID) {
		missing = append(missing, "trailerId")
	}
	if a.To == nil || blank(a.To.Kind) {
		missing = append(missing, "to.kind")
	}
	if a.To == nil || blank(a.To.Code) {
		missing = append(missing, "to.code")
	}
	if len(missing) == 0 {
		return nil
	}
	return problemInvalidArgument(strings.Join(missing, ", ") + " are required")
}

// requestYardMove is the single state-changing delegation. It runs the SAME use
// case as the MCP request_move tool (Yard.RequestMove) behind the same
// idempotency guard, with the same attribution, so the destination rules, the
// reservation and the transactional outbox (YardMoveRequested leaves in the
// unit of work of the move) behave identically whichever protocol asked.
func (d Deps) requestYardMove(ctx context.Context, raw json.RawMessage) (skillDTO, *problem) {
	var args requestMoveArgs
	if prob := decodeArgs(raw, &args); prob != nil {
		return skillDTO{}, prob
	}
	if prob := args.require(); prob != nil {
		return skillDTO{}, prob
	}
	switch {
	case blank(args.IdempotencyKey):
		return skillDTO{}, problemFromError(ctx, errKeyRequired)
	case !validIdempotencyKey(args.IdempotencyKey):
		return skillDTO{}, problemFromError(ctx, errInvalidKey)
	}
	by, err := newInitiator(args.ProposalID, args.ApprovedBy, args.AgentID)
	if err != nil {
		return skillDTO{}, problemFromError(ctx, err)
	}
	fp, err := fingerprint(skillRequestYardMove, args, callArgKeys)
	if err != nil {
		return skillDTO{}, problemFromError(ctx, err)
	}
	mv, replayed, err := keyed(withInitiator(ctx, by), d.Idempotency, d.Clock.Now, args.IdempotencyKey, fp, func(ctx context.Context) (views.Move, error) {
		return d.moveOf(ctx, args)
	})
	if err != nil {
		return skillDTO{}, problemFromError(ctx, err)
	}
	dto := toMoveDTO(mv)
	return skillDTO{Move: &dto, Replayed: replayed, summary: dto.summary(replayed)}, nil
}

// moveOf runs the use case. It returns the RAW error: the idempotency guard
// tells a refusal (stored, replayed) from a failure (rolled back, retryable) by
// the catalogue, and the answer maps the error for the agent afterwards.
func (d Deps) moveOf(ctx context.Context, a requestMoveArgs) (views.Move, error) {
	var dueBy time.Time
	if a.DueBy != "" {
		t, err := time.Parse(time.RFC3339, a.DueBy)
		if err != nil {
			return views.Move{}, shared.Invalid("dueBy must be an RFC 3339 instant")
		}
		dueBy = t.UTC()
	}
	return d.Yard.RequestMove(ctx, usecases.RequestMoveInput{
		TrailerID: strings.TrimSpace(a.TrailerID),
		To:        shared.Location{Kind: shared.LocationKind(a.To.Kind), Code: a.To.Code},
		Reason:    yardmove.Reason(a.Reason),
		Band:      a.PriorityBand,
		DueBy:     dueBy,
	})
}
