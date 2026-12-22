# wp-agent

wp-agent is being built as a Go CLI that audits WordPress sites over SSH. The plan is for rule-based checks to produce the findings, and for an LLM to then investigate their causes using read-only tools.

> Work in progress: `wp-agent audit` runs the rule-based checks, then a Claude model investigates the findings with read-only tools. It needs `ANTHROPIC_API_KEY` or an `ant auth login` session, and so far it has run only against a fake API in the tests. `wp-agent audit --no-llm` runs only the checks and needs no API key.

## Known limitations

- **Windows is untested.** Windows OpenSSH has no connection sharing, so wp-agent opens one connection per command there. That path is covered only by tests that pretend to be Windows. It has never run on a real Windows machine.
- **OpenSSH 7.x is untested.** wp-agent is written for OpenSSH 7.6 or later and has been tried only with newer versions. It doesn't check the version: it only adds a hint when ssh refuses an option.

## License

MIT
