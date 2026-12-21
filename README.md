# wp-agent

wp-agent is being built as a Go CLI that audits WordPress sites over SSH. The plan is for rule-based checks to produce the findings, and for an LLM to then investigate their causes using read-only tools.

> Work in progress: `wp-agent audit --no-llm` runs the rule-based checks. The LLM investigation is not built yet.

## Known limitations

- **Windows is untested.** Windows OpenSSH has no connection sharing, so wp-agent opens one connection per command there. That path is covered only by tests that pretend to be Windows. It has never run on a real Windows machine.
- **OpenSSH 7.x is untested.** wp-agent needs OpenSSH 7.6 or later, but only newer versions have been tried.

## License

MIT
