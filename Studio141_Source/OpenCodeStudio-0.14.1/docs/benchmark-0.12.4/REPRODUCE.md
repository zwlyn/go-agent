# 0.12.4 regression / replay

`go test -run 'Test124|Test123SmallWindowHistory' -v` exercises the new fixes. The normal 14K fixture no longer requires summarization. Forced pressure sets the compaction buffer to 40% and still exercises checkpointing and exact recovery. `baseline-new.log` contains the two reproductions against the unchanged 0.12.3 code; `full-initial.log` records the old test expectation that every successful 14K task must compact. The test was split into normal and forced-pressure cases instead of dropping the compaction assertion entirely.

For the same six-file main decisions and the same extractive summary algorithm, build each version as a console program and run:

```
python docs/benchmark-0.12.4/replay.py /path/to/old-console docs/benchmark-0.12.3/long /tmp/new-old-run
python docs/benchmark-0.12.4/replay.py /path/to/new-console docs/benchmark-0.12.3/long /tmp/new-new-run
```

Both directories must not exist. Only trusted synthetic fixtures. The retained request/response records are replay, not fresh model reasoning. No external API or model key is required. Token estimates and bridge wait times are not model throughput or cache hits.
