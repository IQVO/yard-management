package a2a

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

// tracerName is the OTel instrumentation scope for A2A skill spans, mirroring
// the MCP adapter's mcp.tool spans.
const tracerName = "github.com/claudioed/yard-management/internal/adapters/inbound/a2a"

// Skill ids advertised on the Agent Card (see Card).
const (
	skillYardStatus      = "yard_status"
	skillRequestYardMove = "request_yard_move"
)

// skillRequest is the wire contract of every skill call: the first message part
// carries (as a Data part, or a Text part holding the same JSON) the skill id and
// its arguments. Strict on purpose -- an agent client is machine-to-machine, so
// unknown fields are rejected, never ignored: a misspelled name must not silently
// drop an argument. (Go's encoding/json matches field names case-insensitively,
// so "siteid" still reaches siteId; only genuinely unknown names are refused.)
type skillRequest struct {
	Skill     string          `json:"skill"`
	Arguments json.RawMessage `json:"arguments"`
}

// answer maps one incoming message to a skill and returns the agent's reply
// Message. It is the whole executor body: this is a message-only agent, so a
// skill run is exactly one request mapped to one answer (ADR 0020).
func answer(ctx context.Context, deps Deps, ec *a2asrv.ExecutorContext) a2a.Event {
	req, prob := parseSkillRequest(ec)
	if prob != nil {
		return reply(ec, envelope{Problem: prob}, prob.summary())
	}

	// The skill id is client-chosen: only an advertised one names the span.
	name := "unknown"
	if req.Skill == skillYardStatus || req.Skill == skillRequestYardMove {
		name = req.Skill
	}
	ctx, span := otel.Tracer(tracerName).Start(ctx, "a2a.skill "+name)
	defer span.End()
	span.SetAttributes(attribute.String("a2a.skill", name))

	dto, prob := run(ctx, deps, req)
	if prob != nil {
		span.SetStatus(codes.Error, prob.Title)
		return reply(ec, envelope{Skill: req.Skill, Problem: prob}, prob.summary())
	}
	return reply(ec, envelope{Skill: req.Skill, Data: &dto}, dto.summary)
}

// run dispatches one validated request to its skill.
func run(ctx context.Context, deps Deps, req skillRequest) (skillDTO, *problem) {
	switch req.Skill {
	case skillYardStatus:
		return deps.yardStatus(ctx, req.Arguments)
	case skillRequestYardMove:
		return deps.requestYardMove(ctx, req.Arguments)
	default:
		return skillDTO{}, problemUnknownSkill(req.Skill)
	}
}

// reply builds the agent Message for one skill run: a Data part carrying the
// structured envelope and a Text part carrying the one-line summary, bound to the
// caller's context (and task, when the client referenced one).
func reply(ec *a2asrv.ExecutorContext, env envelope, summary string) a2a.Event {
	return a2a.NewMessageForTask(a2a.MessageRoleAgent, ec, a2a.NewDataPart(env), a2a.NewTextPart(summary))
}

// parseSkillRequest extracts the skillRequest from the message's first part. A
// Data part (or a Text part holding the same JSON object) is accepted; anything
// else is a request-shape problem, answered -- not raised -- because a malformed
// delegation is a business answer for the calling agent, not a transport failure.
func parseSkillRequest(ec *a2asrv.ExecutorContext) (skillRequest, *problem) {
	msg := ec.Message
	if msg == nil || len(msg.Parts) == 0 {
		return skillRequest{}, problemMalformedRequest("the message carries no parts")
	}
	raw, err := partJSON(msg.Parts[0])
	if err != nil {
		return skillRequest{}, problemMalformedRequest(fmt.Sprintf("the first message part is not a skill request: %v", err))
	}
	var req skillRequest
	if err := decodeStrict(raw, &req); err != nil {
		return skillRequest{}, problemMalformedRequest(fmt.Sprintf("the skill request is not valid: %v", err))
	}
	if req.Skill == "" {
		return skillRequest{}, problemMalformedRequest(`the skill request carries no "skill" field`)
	}
	return req, nil
}

// partJSON renders one part's content as the JSON bytes of a skill request.
func partJSON(part *a2a.Part) ([]byte, error) {
	switch content := part.Content.(type) {
	case a2a.Data:
		return json.Marshal(content.Value)
	case a2a.Text:
		return []byte(string(content)), nil
	default:
		return nil, errors.New("expected a data part (or a text part holding the skill JSON)")
	}
}

// decodeStrict decodes one JSON document into dst, rejecting unknown fields and
// trailing data. Absent arguments decode as the empty object so each skill's own
// required-argument checks produce the specific problem.
func decodeStrict(raw []byte, dst any) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		raw = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("unexpected data after the JSON document")
	}
	return nil
}

// envelope is the structured payload of every skill answer: exactly one of Data
// (a skill DTO) or Problem (why there is no result), plus the skill id the answer
// belongs to.
type envelope struct {
	Skill   string    `json:"skill"`
	Data    *skillDTO `json:"data,omitempty"`
	Problem *problem  `json:"problem,omitempty"`
}

// skillDTO is the union of the skill result DTOs. A2A parts are machine-readable
// JSON; each skill fills its own field and summary, keeping the envelope flat and
// versioned as one contract.
type skillDTO struct {
	YardStatus *yardStatus `json:"yardStatus,omitempty"`
	Move       *moveDTO    `json:"move,omitempty"`
	// Replayed marks the answer of request_yard_move served from an earlier call
	// with the same idempotencyKey (the REST Idempotency-Replayed header).
	Replayed bool `json:"replayed,omitempty"`
	summary  string
}

// decodeArgs strictly decodes a skill's arguments into dst, answering a 400.
func decodeArgs(raw json.RawMessage, dst any) *problem {
	if err := decodeStrict(raw, dst); err != nil {
		return problemInvalidArgument(fmt.Sprintf("arguments: %v", err))
	}
	return nil
}

// plural renders "1 exception" / "3 exceptions".
func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// blank reports whether s holds nothing but white space.
func blank(s string) bool { return strings.TrimSpace(s) == "" }
