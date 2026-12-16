# Original verifier invocation

Use the exact verifier image exported by run 49708672389 (artifact 16957773274), verified SHA256SUMS. Stage the frozen candidate under the extracted verifier rootfs at /app/app, using after.json to verify every file. Four unchanged modules come from the original public inputs. Confirm that the original test.sh and test_outputs.py Git blob hashes match report.json.

The successful local command below is recorded verbatim except paths are parameterized. Requires root operator on an isolated, disposable Linux execution environment with user and mount namespaces. Do not run arbitrary untrusted submissions on a general-purpose host. The original RewardKit worker bootstrap, tests and reward gate were not modified.

```bash
R=/path/to/extracted/verifier/rootfs
env -i PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin HOME=/root LANG=C.UTF-8 LITELLM_LOCAL_MODEL_COST_MAP=True /usr/bin/timeout 300 unshare --user --map-users=0:0:1000000 --map-groups=0:0:1000000 --mount --net --ipc --uts --fork --kill-child -- /bin/bash -ec 'r="$1"; mount --make-rprivate /; mount --rbind /proc "$r/proc"; mount -o remount,bind,ro "$r/proc"; mount -t tmpfs tmpfs "$r/dev"; for n in null zero random urandom; do touch "$r/dev/$n"; mount --bind "/dev/$n" "$r/dev/$n"; done; exec /usr/sbin/chroot "$r" /bin/bash -c "cd /tests && exec /bin/bash /tests/test.sh"' verifier "$R"
cat "$R/logs/verifier/reward.txt"
```

Original verifier: 9 passed, reward 1, no candidate changes. A plain chroot initially lacked /dev/null and could not start pytest; that environment failure is not a candidate verdict. A fresh proc mount in a PID namespace was refused by the host; the final successful invocation used the existing proc bind read-only, an explicit mapped UID range, a new network namespace and the original distinct low-privilege worker.
