package factory.managed_launch

default allow := false

allow if {
	input.facts.binding == input.grant.binding
	input.facts.effect == input.grant.effect
	approved_effect
	reviewed_role
	input.not_before <= input.observed_at
	input.observed_at < input.deadline
	input.deadline <= input.expires_at
	input.facts.output_limit <= input.grant.max_output_bytes
}

approved_effect if {
	effect := input.facts.effect
	effect.worktree_access == "read-only"
	effect.mcp_route == "disabled"
	effect.repository_writes == "denied"
	effect.publication == "denied"
	approved_route([effect.kind, effect.network, effect.model_route, effect.credentials])
}

approved_route(route) if route == ["synthetic-read-only", "loopback-only", "synthetic-responses", "synthetic-only"]
approved_route(route) if route == ["synthetic-read-only", "loopback-and-private-relay", "synthetic-host-gateway", "dummy-launch-only"]
approved_route(route) if route == ["reviewed-provider-read-only", "loopback-and-private-relay", "reviewed-provider-responses", "launch-only"]

approved_effect if {
	input.facts.binding.role == "verifier"
	input.facts.binding.manifest_sha256 == ""
	input.facts.effect == {
		"kind": "candidate-check",
		"worktree_access": "read-only",
		"network": "loopback-only",
		"model_route": "disabled",
		"mcp_route": "disabled",
		"credentials": "none",
		"repository_writes": "denied",
		"publication": "denied",
	}
}

reviewed_role if input.facts.binding.role == "builder"
reviewed_role if input.facts.binding.role == "reviewer"
reviewed_role if {
	input.facts.binding.role == "verifier"
	input.facts.effect.kind == "candidate-check"
}
