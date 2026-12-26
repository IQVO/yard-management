package a2a

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/claudioed/yard-management/internal/application/errdesc"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/domain/inspection"
	"github.com/claudioed/yard-management/internal/domain/shared"
	"github.com/claudioed/yard-management/internal/domain/trailer"
	"github.com/claudioed/yard-management/internal/domain/yardmove"
)

// problemBaseURI is the namespace of this service's RFC 7807 "type" URIs. It is
// the SAME namespace the REST adapter uses (internal/adapters/inbound/http
// errors.go), so a delegating agent sees the identical type for the identical
// rejection whichever protocol it came through.
const problemBaseURI = "https://errors.yard-management.warehouse-systems.dev/"

// problem is the RFC 7807-shaped rejection an agent client receives instead of a
// result: domain rejections and request-shape failures are business answers, not
// transport errors, so they travel in the message envelope.
type problem struct {
	Type   string `json:"type"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Status int    `json:"status"`
}

// summary renders the one-line form used for the reply's text part.
func (p *problem) summary() string {
	return fmt.Sprintf("%s (%d): %s", p.Title, p.Status, p.Detail)
}

func newProblem(status int, slug, title, detail string) *problem {
	return &problem{Type: problemBaseURI + slug, Title: title, Detail: detail, Status: status}
}

func problemMalformedRequest(detail string) *problem {
	return newProblem(http.StatusBadRequest, "malformed-skill-request", "Malformed skill request", detail)
}

func problemUnknownSkill(skill string) *problem {
	return newProblem(http.StatusBadRequest, "unknown-skill", "Unknown skill",
		fmt.Sprintf("skill %q is not offered by this agent; the Agent Card lists the supported skills", skill))
}

func problemInvalidArgument(detail string) *problem {
	return newProblem(http.StatusBadRequest, "invalid-argument", "Invalid skill argument", detail)
}

// Errors the adapter raises about the call itself (the REST middleware's, in
// skill vocabulary).
var (
	errKeyRequired = errors.New("idempotencyKey is required: send a unique key per logical request, 1 to 128 printable ASCII characters")
	errInvalidKey  = errors.New("idempotencyKey must be 1 to 128 printable ASCII characters")
	errKeyReused   = errors.New("the idempotencyKey was already used with different arguments")
)

// replayClass is what the idempotency guard does with the refusal of a problem
// type (ADR 0019): the classes of the REST adapter, with the same value for the
// same slug (replay_class_internal_test.go holds the two catalogues to each
// other). The OUTCOME class is not here: it is for a command that commits state
// and then refuses, and request_yard_move cannot answer one (carrier-suspended is
// raised by a gate check-in, which is not a skill).
type replayClass uint8

const (
	// replayUnset is the zero value: no class. No catalogue entry may have it.
	replayUnset replayClass = iota
	// replayFinal: the answer cannot change for this call; the refusal is stored
	// under the key and replayed, the skill's writes roll back.
	replayFinal
	// replayRetryable: nothing was committed and the answer depends on state that
	// can change. Nothing is stored and the key is free again.
	replayRetryable
)

// errorCatalogue pins each typed error a skill can meet to the (status, slug,
// title) the REST adapter answers it with, in the same match order, so a client
// sees one error vocabulary over every surface. It is the subset reachable from
// the two skills (the three reads and RequestMove).
var errorCatalogue = []struct {
	target error
	slug   string
	title  string
	status int
	replay replayClass
}{
	{errKeyRequired, "idempotency-key-required", "Idempotency key is required", http.StatusBadRequest, replayFinal},
	{errInvalidKey, "idempotency-key-invalid", "Idempotency key is invalid", http.StatusBadRequest, replayFinal},
	{errKeyReused, "idempotency-key-reused", "Idempotency key was already used with a different request", http.StatusConflict, replayFinal},

	{usecases.ErrTrailerNotFound, "trailer-not-found", "Trailer not found", http.StatusNotFound, replayFinal},
	{usecases.ErrSiteNotFound, "site-not-found", "Site not found", http.StatusNotFound, replayRetryable},

	{trailer.ErrLocationOccupied, "location-occupied", "Location is occupied", http.StatusConflict, replayRetryable},
	{trailer.ErrDoorClosed, "door-closed", "Door is closed", http.StatusConflict, replayRetryable},
	{trailer.ErrDoorFlowMismatch, "door-flow-mismatch", "Door flow does not match the trailer", http.StatusConflict, replayRetryable},
	{trailer.ErrTrailerOnHold, "trailer-on-hold", "Trailer is on hold", http.StatusConflict, replayRetryable},
	{trailer.ErrPlacementRuleViolated, "placement-rule-violated", "Placement rule violated", http.StatusConflict, replayRetryable},
	{trailer.ErrTrailerStillSecured, "trailer-still-secured", "Trailer is still secured", http.StatusConflict, replayRetryable},
	{inspection.ErrInspectionRequired, "inspection-required", "Inspection required", http.StatusConflict, replayRetryable},
	{inspection.ErrInspectionFailed, "inspection-failed", "Inspection failed", http.StatusConflict, replayRetryable},
	{yardmove.ErrTrailerHasOpenMove, "trailer-has-open-move", "Trailer already has an open move", http.StatusConflict, replayRetryable},
	{yardmove.ErrDestinationReserved, "destination-reserved", "Destination is reserved", http.StatusConflict, replayRetryable},
	{shared.ErrIllegalTransition, "illegal-transition", "Illegal state transition", http.StatusConflict, replayRetryable},
	{ports.ErrConcurrentModification, "concurrent-modification", "Concurrent modification", http.StatusConflict, replayRetryable},

	{shared.ErrUnknownLocation, "unknown-location", "Unknown location", http.StatusUnprocessableEntity, replayRetryable},
	{shared.ErrValidation, "validation", "Validation failed", http.StatusUnprocessableEntity, replayFinal},
}

// entryFor returns the catalogue entry of the first target err matches.
func entryFor(err error) (int, bool) {
	for i, entry := range errorCatalogue {
		if errors.Is(err, entry.target) {
			return i, true
		}
	}
	return 0, false
}

// replayOf returns the replay class of the first catalogue entry err matches; ok
// is false for an error outside the catalogue.
func replayOf(err error) (replayClass, bool) {
	i, ok := entryFor(err)
	if !ok {
		return replayUnset, false
	}
	return errorCatalogue[i].replay, true
}

// refusal is the replay of a stored refusal: the answer the first call got.
type refusal struct {
	status int
	slug   string
	detail string
}

func (r *refusal) Error() string { return r.slug + ": " + r.detail }

// problemFromError maps a use-case, domain or adapter error to a problem answer,
// using the SAME classification as the REST adapter so a delegating agent sees
// the outcome a REST caller would. Domain rejections are EXPECTED business
// outcomes and are answered as RFC 7807-shaped problems; anything unrecognised is
// an internal failure, still answered as a problem -- status 500, infrastructure
// detail withheld -- so the calling agent always receives a structured,
// machine-readable result.
func problemFromError(ctx context.Context, err error) *problem {
	var stored *refusal
	if errors.As(err, &stored) {
		return newProblem(stored.status, stored.slug, titleOf(stored.slug), stored.detail)
	}
	if i, ok := entryFor(err); ok {
		e := errorCatalogue[i]
		return newProblem(e.status, e.slug, e.title, err.Error())
	}
	slog.ErrorContext(ctx, "a2a skill failed with an unexpected error", "error", errdesc.Describe(err))
	return newProblem(http.StatusInternalServerError, "internal-error", "An unexpected internal error occurred",
		"the skill failed; see server logs (trace id in the response metadata)")
}

// titleOf is the catalogue title of slug (the slug itself for an unknown one).
func titleOf(slug string) string {
	for _, e := range errorCatalogue {
		if e.slug == slug {
			return e.title
		}
	}
	return slug
}
