# Hello (process) - example of a process plugin

`run.py` is started by the app for every call of `hello-process.greet`. The program reads one JSON request from stdin and writes one JSON response to stdout (see `run.py` and section 11 of the plugin specification).

**This is third-party code.** The app cannot limit what a process plugin does; importing it asks the user to confirm the risk, enabling it asks again, and every approval card says "third-party code". Prefer a declarative plugin whenever the work can be written as HTTP requests.

The `plugin.yaml` shows, in comments, how to declare code that is downloaded at run time (`third_party_code`, `third_party_sources`).

The tests run the manifest against a fake program (`process:` in the case): they check the parameters the program would receive, not the program itself. Run the script by hand with
`echo '{"action":"greet","params":{"who":"Ada"},"settings":{}}' | python3 run.py`.
