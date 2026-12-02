package mcp

import "github.com/modelcontextprotocol/go-sdk/mcp"

// Authority levels (Agentic Standard v2, AS-1; docs/adr/0007). Every
// registered tool declares exactly one of these in its Meta under
// authorityMetaKey; the fleet rule is .claude/rules/fleet/agent-authority.md.
//
//   - L1 reads facts of this context and changes nothing (the eleven read
//     tools).
//   - L2 recommends or reports a finding from the read models and changes nothing
//     (recommend_next_door, propose_pickup_plan, list_gate_record_gaps, ADR 0021): a
//     person decides, and carries a plan out through the L3 tools below.
//   - L3 changes state: the caller is accountable and a human approval sits
//     between the proposal and the call (the eleven write tools). No ADR grants
//     L4: the `unused` linter rejects constants nothing references, so that
//     constant does not exist.
const (
	// authorityMetaKey is the tools/list _meta key carrying a tool's level.
	authorityMetaKey = "com.warehouse/authority"
	// authorityL1 reads facts and changes nothing.
	authorityL1 = "L1"
	// authorityL2 recommends and changes nothing.
	authorityL2 = "L2"
	// authorityL3 changes state on approval; the call is attributed.
	authorityL3 = "L3"
)

// authorityMeta is the Meta a tool registers to declare its authority level
// (the fleet-pinned declaration shape; internal/architecture
// mcp_authority_fitness_test.go enforces it).
func authorityMeta(level string) mcp.Meta { return mcp.Meta{authorityMetaKey: level} }
