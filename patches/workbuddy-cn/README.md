# WorkBuddy CN DeepSeek conversation affinity

Applies to the separate Lxapk/workbuddy-cpa-plugin v0.2.6 worker, not the main gateway.
Build from a clean checkout on Linux amd64 with Go and a C compiler:

```sh
patch_dir="$PWD/patches/workbuddy-cn"
git clone https://github.com/Lxapk/workbuddy-cpa-plugin.git workbuddy-src
cd workbuddy-src
git checkout --detach 3eff5f8499f0091c83b294b0389d88d311bf43f4
git apply --check "$patch_dir/affinity.patch" && git apply "$patch_dir/affinity.patch"
CGO_ENABLED=0 go test ./...
CGO_ENABLED=1 go build -buildmode=c-shared -trimpath -o workbuddy.so .
CGO_ENABLED=1 go run ./smoke ./workbuddy.so
```

Only domestic deepseek-v4.1-flash uses a stable conversation ID. Without an
explicit session the fallback needs the first user content and a sufficiently
long historical tool call ID. Absent either, the ID stays random. Request and
message IDs still rotate. Reapply and retest when upgrading the worker.
