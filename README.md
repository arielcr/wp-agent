# wp-agent

wp-agent is being built as a Go CLI that audits WordPress sites over SSH. The plan is for rule-based checks to produce the findings, and for an LLM to then investigate their causes using read-only tools.

> Work in progress: `wp-agent audit --no-llm` runs the rule-based checks. The LLM investigation is not built yet.

## License

MIT
