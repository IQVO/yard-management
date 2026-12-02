// Package a2a is the inbound Agent2Agent adapter: it exposes this bounded
// context to the fleet's agent ecosystem as a third driving adapter over the
// same application-layer use cases the REST and MCP adapters use. It is built
// on the official A2A Go SDK (a2aproject/a2a-go) and speaks JSON-RPC 2.0 over
// HTTP, with the Agent Card served at the well-known path.
//
// Per docs/adr/0020-a2a-inbound-adapter.md, A2A is the DELEGATION channel
// between bounded contexts: an agent client sends a goal-shaped skill request
// as a structured message part and this agent answers from its own state
// through its own use cases. It is not a data-sync channel -- facts between
// contexts still travel exclusively as CloudEvents on Kafka, including the
// event raised by the write skill through the transactional outbox.
//
// Like the MCP adapter (ADR 0007), this package depends inward on the
// application layer (use cases and ports) and the domain only -- never on an
// outbound adapter or on a sibling inbound adapter -- and nothing depends on it
// (internal/architecture's TestA2AAdapterDependencyRule). The composition root
// (cmd/a2a) wires concrete repositories into the use cases. Domain structs never
// leak across the message boundary. There is no auth of any kind (fleet-wide
// revert 2026-09-11; TestNoAuthMiddlewareReintroduced).
package a2a

import (
	"context"
	"iter"
	"net/http"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"github.com/claudioed/yard-management/internal/application/ports"
	"github.com/claudioed/yard-management/internal/application/usecases"
)

// contentTypeJSON is the structured content mode this agent accepts and emits.
const contentTypeJSON = "application/json"

// Config carries the deployment-specific identity of this agent: the absolute
// URL clients use to reach its JSON-RPC endpoint (advertised on the Agent Card)
// and the card version. It is supplied by the composition root from
// A2A_AGENT_URL; the card MUST advertise a URL the fleet's agent clients can
// actually dial (in-cluster: http://<release>-a2a.<ns>.svc.cluster.local:8093/).
type Config struct {
	AgentURL string
	Version  string
}

// Deps is everything the A2A skills need, injected by the composition root. The
// use cases are the SAME ones the REST and MCP adapters call (the three reads
// behind get_trailer, list_trailers and get_yard_board, and RequestMove behind
// request_move); the adapter never constructs an outbound adapter itself.
type Deps struct {
	// Yard is the application service: every skill is a composition of its methods.
	Yard *usecases.Yard
	// Clock is the instant dwell and overdue minutes are measured at.
	Clock ports.Clock
	// Idempotency guards the write skill: the key is required and replays the
	// first answer, over the same store the REST Idempotency-Key and the MCP
	// idempotencyKey use.
	Idempotency IdempotencyDeps
}

// Card builds this agent's Agent Card (ADR 0020). The surface is two curated,
// goal-shaped skills -- not one skill per endpoint, the same curation discipline
// ADR 0007 applied to MCP tools. yard_status answers "where is this trailer, what
// is on site, what needs attention first" (L1, composed from get_trailer,
// list_trailers and get_yard_board); request_yard_move is the single
// state-changing delegation (L3, the use case behind request_move). The card
// declares no security schemes on purpose: this surface is unauthenticated by the
// same fleet-wide decision as REST and MCP.
func Card(cfg Config) *a2a.AgentCard {
	return &a2a.AgentCard{
		Name:        "yard-management",
		Description: "Yard Management agent for the Warehouse Execution System: answers where a trailer is, what is on a site's yard and which exceptions need attention first (holds, overdue moves, expired hostler leases), ranked by rule, and requests the move of a trailer to a free spot or door, exactly as the REST and MCP request-move operation does. It answers from this context's own yard state and never reads another context. The actions of the gate clerk, the hostler and the dock operator (check-in, check-out, claim, complete, door work) stay with the floor client and are not offered here.",
		Version:     cfg.Version,
		Provider: &a2a.AgentProvider{
			Org: "IQVO",
			URL: "https://github.com/IQVO/yard-management",
		},
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(cfg.AgentURL, a2a.TransportProtocolJSONRPC),
		},
		DefaultInputModes:  []string{contentTypeJSON, "text/plain"},
		DefaultOutputModes: []string{contentTypeJSON, "text/plain"},
		Capabilities:       a2a.AgentCapabilities{Streaming: false},
		Skills: []a2a.AgentSkill{
			{
				ID:          skillYardStatus,
				Name:        "Yard status and ranked exceptions",
				Description: "Read (L1): where a trailer is, what is on a site and what needs attention first. Pass exactly one of trailerId (one trailer by id, departed ones included), unitNumber (the trailers on site with that unit number; siteId optionally narrows it) or siteId (every trailer on that site with its location, the spot and door occupancy, the open moves and the exceptions). Each trailer shows its state, location, load state, door work, seal, hold, open move and dwell minutes. exceptions are ranked by rule, not by judgement: trailers on hold first (SECURITY, SEAL_BROKEN, DAMAGED, NOT_FOUND, QUALITY, then longest on site), then moves past their dueBy (longest overdue first), then hostler leases that expired. Changes nothing.",
				Tags:        []string{"yard", "trailer", "read", "authority:L1"},
				InputModes:  []string{contentTypeJSON},
				Examples: []string{
					`{"skill":"yard_status","arguments":{"siteId":"WH1"}}`,
					`{"skill":"yard_status","arguments":{"unitNumber":"T-100","siteId":"WH1"}}`,
					`{"skill":"yard_status","arguments":{"trailerId":"trl-1b4e28ba-2fa1-4d3c-8f6e-0a1b2c3d4e5f"}}`,
				},
			},
			{
				ID:          skillRequestYardMove,
				Name:        "Request a yard move",
				Description: "Write (L3): asks for a trailer to be moved to a free spot or door of its site, exactly as the REST and MCP request-move operation does. The destination is validated now (known active slot, door open and flow-compatible, trailer not on hold or still secured, placement and inspection rules) and RESERVED by the open move; a hostler then claims it from the floor client. Changes state: call it only for a move a human approved, and pass proposalId, approvedBy and agentId so the YardMoveRequested event it raises is attributable (initiated_by). idempotencyKey is REQUIRED (1 to 128 printable ASCII characters): a retry with the same key and arguments returns the first answer, the same key with other arguments is refused with idempotency-key-reused. reason (TO_DOOR, FROM_DOOR, RELOCATE or TO_HOLDING), priorityBand (1 most urgent to 9) and dueBy (RFC 3339) are optional.",
				Tags:        []string{"yard", "move", "write", "authority:L3"},
				InputModes:  []string{contentTypeJSON},
				Examples: []string{
					`{"skill":"request_yard_move","arguments":{"idempotencyKey":"mv-2026-11-05-0001","trailerId":"trl-1b4e28ba-2fa1-4d3c-8f6e-0a1b2c3d4e5f","to":{"kind":"DOOR","code":"WH1-D02"},"priorityBand":3,"dueBy":"2026-11-05T16:00:00Z","proposalId":"prop-9","approvedBy":"sup-alice","agentId":"ops-agent-1"}}`,
				},
			},
		},
	}
}

// NewExecutor returns the AgentExecutor that maps an incoming message to a
// skill and answers with a single agent Message (a message-only agent in A2A
// terms): both curated skills are transactional request/response work, so there
// is no long-running Task lifecycle to track. The response carries the caller's
// contextId (and taskId when the client referenced one) so a delegating saga can
// group its interactions.
func NewExecutor(deps Deps) a2asrv.AgentExecutor {
	return a2asrv.AgentExecutorFunc(func(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[a2a.Event, error] {
		return func(yield func(a2a.Event, error) bool) {
			yield(answer(ctx, deps, ec), nil)
		}
	})
}

// Handler wires the executor into the transport-agnostic A2A request handler and
// wraps it in the JSON-RPC 2.0 HTTP handler -- the only transport this agent
// ships (ADR 0020), mirroring ADR 0007's "Streamable HTTP only" minimalism for
// MCP.
func Handler(executor a2asrv.AgentExecutor) http.Handler {
	return a2asrv.NewJSONRPCHandler(a2asrv.NewHandler(executor))
}
