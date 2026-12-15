# 0.12.6 reproduction

- `go test ./... -run 'Test126|TestAutomaticRecall' -v -count=1`
- `go test ./... -count=1`
- `go test -race ./... -count=1 -timeout=65s`
- `go vet ./...`
- `for f in tests/*.test.js; do node "$f"; done`
- `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags='-s -w -H windowsgui' -o OpenCodeStudio_0.12.6.exe .`
- For baseline: extract original 0.12.5 source, copy only `automatic126_test.go` into its root, run `STUDIO126_BASELINE=1 go test . -run Test126AutomaticRecallRuntime -count=1 -v`. The test derives the output from actual request text; the scripted model explicitly retrieves record 4 when the identifier is absent. Both versions must produce the same value in a real file. Summaries deliberately omit that identifier. The input-token metric is the existing Studio estimator, not service usage or latency.
