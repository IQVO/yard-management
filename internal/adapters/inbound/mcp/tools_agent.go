package mcp

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/claudioed/yard-management/internal/application/usecases"
	"github.com/claudioed/yard-management/internal/application/views"
	"github.com/claudioed/yard-management/internal/domain/shared"
)

// The four agent-feature tools of ADR 0021 (plan items YF-35 to YF-38). Three are L2:
// they compute a recommendation or a finding from the read models and change nothing,
// so the human decides and, for a plan, carries the steps out through the L3 tools that
// already exist. One is an L1 read. None takes an idempotency key: none writes. Minutes
// only; no tool here returns an amount of money.

func (d Deps) recommendNextDoor(ctx context.Context, in siteInput) (views.NextDoor, error) {
	out, err := d.Yard.RecommendNextDoor(ctx, in.SiteID)
	return out, orMapped(ctx, err)
}

func (d Deps) proposePickupPlan(ctx context.Context, in proposePickupPlanInput) (views.PickupPlan, error) {
	at, err := time.Parse(time.RFC3339, in.PickupAt)
	if err != nil {
		return views.PickupPlan{}, mapError(ctx, shared.Invalid("pickupAt must be an RFC 3339 instant"))
	}
	out, err := d.Yard.ProposePickupPlan(ctx, usecases.PickupPlanInput{AppointmentID: in.AppointmentID, TrailerID: in.TrailerID, PickupAt: at.UTC()})
	return out, orMapped(ctx, err)
}

func (d Deps) listGateRecordGaps(ctx context.Context, in siteInput) (views.GateRecordGaps, error) {
	out, err := d.Yard.ListGateRecordGaps(ctx, in.SiteID)
	return out, orMapped(ctx, err)
}

func (d Deps) checkTimeOnSite(ctx context.Context, in checkTimeOnSiteInput) (views.TimeOnSite, error) {
	out, err := d.Yard.CheckTimeOnSite(ctx, in.VisitID, in.ClaimedMinutes)
	return out, orMapped(ctx, err)
}

// registerAgentTools adds the three L2 recommendation tools and the L1 time-on-site check.
func (d Deps) registerAgentTools(server *mcp.Server) {
	closedWorld := false

	addRead(server, &mcp.Tool{
		Name: "recommend_next_door",
		Description: "Recommend which waiting trailer of a site should get the next free door (L2: recommends, changes nothing; the dock lead decides). Ranks the parked " +
			"trailers by the minutes left on the yard policy's detention free time, least first (a site with no free time uses the dwell threshold of the trailer's kind; no number " +
			"means no clock and the trailer ranks last), then longer dwell, then hazmat before reefer before none, then trailer id. Each row has a reasonCode, the free doors the " +
			"trailer may take now and whether a PRE_DOCK inspection is still pending. Held trailers and trailers with an open move are not ranked: they are listed in excluded with the reason. " +
			"Deterministic: the same yard gives the same ranking. Minutes only, never an amount. Act on it with request_move. Read-only; fails with site-not-found for a site with no known location.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL2),
	}, d.recommendNextDoor)

	addRead(server, &mcp.Tool{
		Name: "propose_pickup_plan",
		Description: "Propose the preparation of a pickup (L2: a plan, no write). Give an appointment reference or a trailer id and the pickup time (RFC 3339). It chooses the trailer " +
			"(the one that came for the appointment) and lists the steps still to do, timed backward from the pickup: the PRE_DOCK and PRE_DEPARTURE inspections the site policy requires and the " +
			"trailer has not passed, the seal check of a loaded trailer, the move to a door (the appointment's door when the trailer may take it, else the first free door). Each step names the L3 tool " +
			"that carries it out (open_inspection, record_seal, request_move) and its arguments; the human approves and calls them. The move takes the policy's hostler lease; inspections and the seal " +
			"check use fixed planning allowances (durationSource says which). escalate is true, with escalationReasons, when a person must decide: unknown appointment, no trailer, a trailer on hold, " +
			"with an open move or gone, no door, or no sequence that fits before the pickup. Read-only; a bad pickupAt or both or neither reference fails with validation, an unknown trailer with trailer-not-found.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL2),
	}, d.proposePickupPlan)

	addRead(server, &mcp.Tool{
		Name: "list_gate_record_gaps",
		Description: "List where the gate record of a site does not add up (L2: findings with evidence; nothing is corrected). missingCheckOuts are visits still CHECKED_IN past the policy time " +
			"(the detention free time, or the longest dwell threshold of the kinds the visit brought when the site declares no free time), with arrival, minutes on site, the limit and its source and the trailer ids. " +
			"unseenTrailers are units a closed yard check saw that the board does not hold, with the check id, location and closing time (the latest five closed checks are read). " +
			"unjudgedVisitIds are open visits the policy has no number to judge: they are not clean. A person decides any correction. Read-only; fails with site-not-found for a site with no known location.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL2),
	}, d.listGateRecordGaps)

	addRead(server, &mcp.Tool{
		Name: "check_time_on_site",
		Description: "Check the time a visit spent on site against the gate record (L1). Answers the recorded gate-in, the gate-out or ON_SITE (still on site: minutes run to asOf), REJECTED for a visit " +
			"the gate turned away, the whole recorded minutes and the events with their timestamps. With claimedMinutes it adds differenceMinutes (claimed minus recorded) and a verdict " +
			"(MATCHES_RECORD, EXCEEDS_RECORD, BELOW_RECORD). Minutes only, never an amount. Read-only; fails with visit-not-found for an unknown id and validation for a negative claim.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.checkTimeOnSite)
}
