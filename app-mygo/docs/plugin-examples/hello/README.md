# Hello

The smallest declarative plugin. It has no secret and no setting; its one action `hello.greet` is read-only (GET), so it needs no approval.

Read `plugin.yaml` top to bottom: the header, the one allowed host under `permissions.network`, a `healthcheck`, and an action with a parameter, a request and a `result` that keeps two fields.

Try it: `plugin test docs/plugin-examples/hello`.
