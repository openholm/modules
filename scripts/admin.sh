#!/bin/sh
# Builds or checks the admin extensions of the modules in this repo: every <module>/admin/package.json. It runs in the
# core's Node image with the toolchain of the core checkout (CORE, default ../core from the repo root), whose
# admin/node_modules must be installed and whose API types generated (make openapi, pnpm gen): the type check reads the
# SDK's source. A module has no npm packages of its own (core/admin/sdk/preset.js).
#
#   scripts/admin.sh build   writes <module>/admin/dist, which is committed and embedded by the module's Go package
#   scripts/admin.sh test    type check and Vitest for each, then a fresh build compared with the committed dist
#
# The same script serves a site repo with client modules: run it from that repo's root with CORE set.
set -eu
mode=${1:-test}
core=$(cd "${CORE:-../core}" && pwd)
bin=$core/admin/node_modules
[ -x "$bin/.bin/vite" ] || [ -f "$bin/vite/bin/vite.js" ] || { echo "admin: no toolchain in $core/admin/node_modules: install the core's admin first" >&2; exit 1; }
[ -f "$core/admin/src/api/schema.d.ts" ] || { echo "admin: no API types in $core/admin/src/api/schema.d.ts: generate them first (make openapi, then pnpm gen, in the core)" >&2; exit 1; }
vite() { node "$bin/vite/bin/vite.js" "$@"; }

found=0
for pkg in */admin/package.json modules/*/admin/package.json; do
  [ -f "$pkg" ] || continue
  found=1
  dir=$(dirname "$pkg")
  module=$(dirname "$dir")
  case $mode in
  build)
    echo "admin: building $module"
    (cd "$dir" && vite build --logLevel warn)
    ;;
  test)
    echo "admin: checking $module"
    (cd "$dir" && node "$bin/typescript/bin/tsc" -p . && node "$bin/vitest/vitest.mjs" run)
    # The committed build must be what the sources build to now: the Go package embeds it as it is.
    tmp=$(mktemp -d)
    (cd "$dir" && vite build --logLevel error --outDir "$tmp/dist" --emptyOutDir)
    if ! diff -r "$tmp/dist" "$dir/dist" >/dev/null 2>&1; then
      diff -rq "$tmp/dist" "$dir/dist" >&2 || true
      rm -rf "$tmp"
      echo "$module: admin/dist is stale, run make admin" >&2
      exit 1
    fi
    rm -rf "$tmp"
    ;;
  *)
    echo "usage: scripts/admin.sh build|test" >&2
    exit 2
    ;;
  esac
done
[ "$found" = 1 ] || echo "admin: no module has an admin extension"
