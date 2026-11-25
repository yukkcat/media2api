# Media2API Plugins

Plugins define how Media2API speaks a Client or Provider protocol. Each plugin
has a stable identity and version; the Client and Provider directions are
independent and meet at the shared image contract.

## Plugin Types

- **Built-in adapters** are registered by the application and provide the
  supported OpenAI, Gemini, platform, and other bundled protocol behavior.
- **Declarative plugins** describe bounded JSON request/response mappings and
  templates. They do not execute arbitrary code.
- **Trusted Go plugins** provide compiled implementations registered by the
  host application. They run with the host process's permissions and must be
  reviewed and built as part of the application deployment.

The Operator catalog exposes plugin identity, version, direction, declared
capabilities, and documentation. A plugin manifest does not install executable
code or grant provider execution permissions by itself.

## Configuration and Execution

Client adapters decode caller requests and project results into a protocol-native
response. Provider adapters encode requests for an upstream Channel and decode
its response. A Model Revision binds compatible Client and Provider behavior
through route candidates. The selected route freezes its adapter and template
versions for the Attempt.

Channel creation and model routing use exact published adapter revisions.
Declarative custom mappings are validated against the host's bounded template
contract. Provider execution, credentials, scheduling, and artifact storage
remain owned by Media2API's host runtime.

## Plugin Sources and Development

Plugin package and source synchronization are documented in
[plugin sources](plugin-sources.md). The public interfaces and conformance
helpers are in [the SDK](sdk.md), and plugin-provided API documentation follows
the [documentation contract](plugin-documentation-work-contract.md). Example
trusted adapters are in [`examples/echo-client`](../examples/echo-client/) and
[`examples/echo-provider`](../examples/echo-provider/).
