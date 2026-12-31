# Rollover live benchmark

Drives one live model turn per segment, inserts a real `Controller.Rollover` +
`Resume` between segments, then asks the model to recover every planted
`SCOPE_NNN -> VALUE_NNN_Z9` mapping from the compressed continuation context.

```sh
# deterministic harness self-test (no key)
go run ./benchmarks/rollover-live -offline -segments 3

# live run (costs provider tokens)
DEEPSEEK_API_KEY=... go run ./benchmarks/rollover-live -segments 4 -filler-bytes 4000 -out report.json
```

Flags: `-segments`, `-filler-bytes`, `-model`, `-base-url`, `-workdir`, `-out`.
The JSON report lists every probe answer so a hit/miss can be audited.
