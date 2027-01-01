# Script engine spike (ADR-0018)

Measures Starlark and goja on the same indicator scripts (`scripts/`), runs
adversarial scripts under the proposed caps (`scripts/adversarial/`) and goja's
known crash inputs, each in a child process, and prints the results as Markdown:

```sh
cd spikes/script-engine && go run .
```

It is its own module so neither engine enters the main `go.mod`. The results
and the machine they came from are recorded in
[ADR-0018](../../docs/adr/0018-user-script-engine.md).
