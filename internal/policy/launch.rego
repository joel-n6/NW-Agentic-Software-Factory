package factory.managed_launch

default allow := false

allow if {
	input.facts.binding == input.grant.binding
	input.facts.effect == input.grant.effect
	input.facts.effect == {
		"kind": "synthetic-read-only",
		"worktree_access": "read-only",
		"network": "loopback-only",
		"model_route": "synthetic-responses",
		"mcp_route": "disabled",
		"credentials": "synthetic-only",
		"repository_writes": "denied",
		"publication": "denied",
	}
	reviewed_role
	input.not_before <= input.observed_at
	input.observed_at < input.deadline
	input.deadline <= input.expires_at
	input.facts.output_limit <= input.grant.max_output_bytes
}

reviewed_role if input.facts.binding.role == "builder"
reviewed_role if input.facts.binding.role == "reviewer"
