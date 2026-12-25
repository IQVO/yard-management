package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

const tracerName = "github.com/claudioed/yard-management/internal/adapters/inbound/mcp"

// traceToolCalls records one span per tools/call. The tool name is
// client-chosen until the SDK has accepted it, so a refused call stays
// "unknown"; no argument or error text reaches the span.
func traceToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok {
			return next(ctx, method, req)
		}
		ctx, span := otel.Tracer(tracerName).Start(ctx, "mcp.tool unknown")
		defer span.End()

		res, err := next(ctx, method, req)
		if err != nil {
			span.SetStatus(codes.Error, "tool call refused")
			return res, err
		}
		span.SetName("mcp.tool " + call.Params.Name)
		span.SetAttributes(attribute.String("mcp.tool", call.Params.Name))
		if out, ok := res.(*mcp.CallToolResult); ok && out.IsError {
			span.SetStatus(codes.Error, "tool returned an error")
		}
		return res, nil
	}
}
