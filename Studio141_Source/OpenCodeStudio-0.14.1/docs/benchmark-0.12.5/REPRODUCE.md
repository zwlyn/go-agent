# 0.12.5 regression
`go test -run '^Test125' -v`, `go test ./internal/taskstate -v`, `go test -race ./...`, `go vet ./...`.
The old version can reproduce the controlled wire-level failure by copying the integration test (removing the taskstate import and new API assertions). See baseline.log. The live folder contains actual per-round model bridge requests and manually supplied ChatGPT responses, task state and independent report. No private model credentials are needed. The six-file run is not a controlled speed comparison with the previous fixed replay.
