# AIM SDK Documentation

This directory contains comprehensive integration guides and configuration documentation for the AIM Python SDK.

## Integration Guides

### Framework Integrations

- **[LANGCHAIN_INTEGRATION.md](./LANGCHAIN_INTEGRATION.md)** - Complete guide for integrating AIM with LangChain agents
  - Logging every tool call with `AIMCallbackHandler`
  - Verifying a tool before it runs with `@aim_verify`
  - Wrapping existing tools with `wrap_tools_with_aim`
  - Risk levels per tool

- **[CREWAI_INTEGRATION.md](./CREWAI_INTEGRATION.md)** - Integration guide for CrewAI agents
  - Agent decorator usage
  - Task and crew integration
  - Multi-agent coordination with AIM
  - Security and trust scoring

- **[MCP_INTEGRATION.md](./MCP_INTEGRATION.md)** - Model Context Protocol (MCP) server integration
  - MCP server registration
  - Cryptographic verification
  - Server lifecycle management
  - Real-time verification

## Configuration

- **[ENV_CONFIG.md](./ENV_CONFIG.md)** - Environment variables and configuration options
  - Authentication settings
  - API endpoint configuration
  - Logging and debugging
  - Security options

- **[VERSIONING.md](./VERSIONING.md)** - SDK versioning strategy and release process
  - Semantic versioning explained
  - VERSION file usage
  - Compatibility guarantees
  - Upgrade guides
  - Support policy

## Quick Start

For basic usage and getting started, see the main [README.md](../README.md) in the SDK root directory.

With the SDK built from this repository, against a server that offers the registration challenge, an agent that `secure()` or `register_agent()` registers after a sign-in or with an API key, or that `AIMClient.create_new_agent()` registers, is verified at registration in monitoring mode, because it proves it holds its key, and stays pending in strict mode.

For working code examples, check the [examples/](../examples/) directory.

## Additional Resources

- **[Main SDK README](../README.md)** - Installation, quick start, and basic usage
- **[Examples](../examples/)** - Working code examples
- **[Tests](https://github.com/opena2a-org/agent-identity-management/tree/main/sdk/python/tests)** - The SDK's test suite, in the repository; the SDK download does not include it

## Contributing

When adding new integration guides:
1. Follow the existing document structure
2. Include working code examples
3. Document all configuration options
4. Add troubleshooting section
5. Update this README with a link to your guide

---

**Last Updated**: October 2024
