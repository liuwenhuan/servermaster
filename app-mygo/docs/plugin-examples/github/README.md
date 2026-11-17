# GitHub (example)

Reads a repository and its issues, opens an issue, closes an issue. It shows:

- a `secret` setting with deployment help, injected by `auth` (never by the actions);
- path parameters with a `pattern`;
- a body whose optional fields are left out when the parameter is not given (`text`, `labels`);
- a change with a `preview`: the user approves the real issue title, and the action stops if it changed after approval.

This is a teaching example. Check the endpoints against the GitHub REST documentation before relying on it.
