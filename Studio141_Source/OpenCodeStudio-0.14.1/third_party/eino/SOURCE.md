# Source attribution

CloudWeGo Eino, supplied archive `eino-main.zip`, `adk/prebuilt/planexecute/plan_execute.go` (Copyright 2025 CloudWeGo Authors, Apache-2.0). SHA-256 of archive is recorded in the 0.13.1 report.

Studio adapts the ordered plan, FirstStep, executed-step ledger, and remaining-plan replacement from that implementation into its existing Go loop. Studio does not import the Eino SDK or claim equivalence with Eino's ADK, Compose, structured models, checkpointing or agent routing. Planner and replanner reuse the existing `todowrite` interface with a restricted tool snapshot; the actual executor and completion checks are unchanged. See `internal/planexecute/plan.go`.

The Studio adapter additionally allows the executor to explicitly advance to the immediate unchanged next step without a separate replan call when there was no failure, and records aborted steps with runtime-owned failed evidence before replanning. These are Studio adaptations, not upstream Eino behavior.

0.13.6: inspected `adk/agent_tool.go` and `adk/prebuilt/supervisor/supervisor.go`; the latter explicitly recommends scoped AgentTool/DeepAgent over full-context Supervisor transfer for most multi-agent scenarios. Studio adapts explicit request-only context and scoped branch results, without importing Eino SDK or full-context transfer.

0.13.7: inspected `compose/checkpoint.go` (checkpoint store/identity, explicit force-new-run); adapted safe boundary binding and existing persisted Session rather than importing the SDK.
