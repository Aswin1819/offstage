#!/usr/bin/env bash
# The plugin's launcher, run from Claude Code's plugin cache, must download
# the release that the plugin pins. The cache holds go.mod and cmd/ but no
# .git, so install.sh took it for a checkout and built from source when go
# was on PATH. That binary reported version "source", and the launcher never
# replaced it again. Runs with a temporary HOME, a local release and stub
# commands; it changes nothing on the machine.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
want=v0.11.0-beta.22
case $(uname -m) in x86_64) a=amd64 ;; aarch64) a=arm64 ;; *) echo "SKIP unknown arch"; exit 0 ;; esac

# The plugin cache: the repository files without .git.
mkdir -p "$tmp/plugin"
git -C "$here" ls-files --cached --others --exclude-standard -z | (cd "$here" && while IFS= read -r -d '' file; do [ ! -f "$file" ] || cp --parents "$file" "$tmp/plugin"; done)
printf '{"version":"%s"}\n' "${want#v}" > "$tmp/plugin/.claude-plugin/plugin.json"
# The release: a stub binary that reports the pinned version.
mkdir -p "$tmp/release" "$tmp/stub"
printf '#!/bin/sh\n[ "$1" = version ] && echo %s\nexit 0\n' "$want" > "$tmp/release/offstage-linux-$a"
(cd "$tmp/release" && sha256sum "offstage-linux-$a" > SHA256SUMS)
printf '#!/bin/sh\nexit 0\n' > "$tmp/release/bare-mcp-linux-$a"
cp "$tmp/release/bare-mcp-linux-$a" "$tmp/release/bare-drive-linux-$a"
(cd "$tmp/release" && sha256sum "bare-mcp-linux-$a" "bare-drive-linux-$a" >> SHA256SUMS)
# go must not run: it would build from source.
printf '#!/bin/sh\necho go-ran > "%s/go-ran"\nexit 1\n' "$tmp" > "$tmp/stub/go"
chmod +x "$tmp/stub/go"
# The binary in place before the update: an old release, or one built from
# the cache by the old launcher.
for old in v0.0.1-beta.1 source; do
rm -f "$tmp/go-ran"
mkdir -p "$tmp/home/.local/bin"
printf '#!/bin/sh\n[ "$1" = version ] && echo %s\nexit 0\n' "$old" > "$tmp/home/.local/bin/offstage"
chmod +x "$tmp/home/.local/bin/offstage"

env -i PATH="$tmp/stub:/usr/bin:/bin" HOME="$tmp/home" OFFSTAGE_RELEASE_BASE="file://$tmp/release" OFFSTAGE_BARE_RELEASE_BASE="file://$tmp/release" \
  bash "$tmp/plugin/bin/offstage-mcp" </dev/null >/dev/null 2>"$tmp/err"
# An installed payload is updated in the background.
for _ in $(seq 50); do [ "$("$tmp/home/.local/bin/offstage" version)" = "$want" ] && break; sleep 0.2; done
got=$("$tmp/home/.local/bin/offstage" version)
if [ "$got" = "$want" ] && [ ! -e "$tmp/go-ran" ]; then echo "PASS the launcher replaces $old with the pinned release $want"
else echo "FAIL from $old: installed version $got (want $want), go ran: $([ -e "$tmp/go-ran" ] && echo yes || echo no)"; cat "$tmp/err"; exit 1; fi
done
rm "$tmp/home/.local/bin/bare-drive"
env -i PATH="$tmp/stub:/usr/bin:/bin" HOME="$tmp/home" OFFSTAGE_RELEASE_BASE="file://$tmp/release" OFFSTAGE_BARE_RELEASE_BASE="file://$tmp/release" \
  bash "$tmp/plugin/bin/offstage-mcp" </dev/null >/dev/null 2>"$tmp/err"
[ -x "$tmp/home/.local/bin/bare-drive" ] || { cat "$tmp/err"; exit 1; }
echo 'PASS the launcher repairs missing Bare beside a current offstage'

printf '#!/bin/sh\n[ "$1" = version ] && echo v0.0.1\nexit 0\n' > "$tmp/home/.local/bin/offstage"
before=$(sha256sum "$tmp/home/.local/bin/offstage")
env -i PATH="$tmp/stub:/usr/bin:/bin" HOME="$tmp/home" OFFSTAGE_RELEASE_BASE="file://$tmp/release" OFFSTAGE_BARE_RELEASE_BASE="file://$tmp/release" \
  bash "$tmp/plugin/bin/offstage-mcp" </dev/null >/dev/null 2>"$tmp/err"
[ "$before" = "$(sha256sum "$tmp/home/.local/bin/offstage")" ] || { cat "$tmp/err"; exit 1; }
echo 'PASS a newer beta plugin does not replace a stable installation'

# A client stops a server that does not answer in 30 s. A stalled download
# must not delay it: the launcher serves the installed payload at once.
mkdir -p "$tmp/stall" "$tmp/stall-home/.local/bin"
mkfifo "$tmp/stall/release.tsv"
printf '#!/bin/sh\n[ "$1" = version ] && echo v0.0.1-beta.1\n[ "$1" = mcp ] && echo served\nexit 0\n' > "$tmp/stall-home/.local/bin/offstage"
printf '#!/bin/sh\nexit 0\n' > "$tmp/stall-home/.local/bin/bare-mcp"
cp "$tmp/stall-home/.local/bin/bare-mcp" "$tmp/stall-home/.local/bin/bare-drive"
chmod +x "$tmp/stall-home/.local/bin/"*
got=$(env -i PATH="$tmp/stub:/usr/bin:/bin" HOME="$tmp/stall-home" OFFSTAGE_RELEASE_BASE="file://$tmp/stall" OFFSTAGE_BARE_RELEASE_BASE="file://$tmp/stall" \
  timeout 10 bash "$tmp/plugin/bin/offstage-mcp" </dev/null 2>"$tmp/err") || true
# End the stalled download.
timeout 5 sh -c ': > "$1"' sh "$tmp/stall/release.tsv" || true
[ "$got" = served ] || { echo "FAIL a stalled update delayed the server"; cat "$tmp/err"; exit 1; }
echo 'PASS a stalled update does not delay the server'

# A fresh stable plugin uses the latest promoted release instead of its own
# checkout pin, which can already point at the next candidate.
stable=v0.11.0
printf '{"version":"0.11.1"}\n' > "$tmp/plugin/.claude-plugin/plugin.json"
printf '#!/bin/sh\n[ "$1" = version ] && echo %s\nexit 0\n' "$stable" > "$tmp/release/offstage-linux-$a"
{
  printf 'format\t1\noffstage\t%s\ncommit\t0708a392a2aa4e9253b3d057e42ce0ae2764104c\nbare\tv0.1.34\n' "$stable"
  for asset in "offstage-linux-$a" "bare-mcp-linux-$a" "bare-drive-linux-$a"; do
    read -r digest _ < <(sha256sum "$tmp/release/$asset")
    printf 'asset\t%s\t%s\n' "$asset" "$digest"
  done
} > "$tmp/release/release.tsv"
cat > "$tmp/stub/curl" <<EOF
#!/bin/sh
case "\$*" in
  *releases/latest) printf 'https://github.com/mrwick1/offstage/releases/tag/%s' "$stable" ;;
  *) exec "$(command -v curl)" "\$@" ;;
esac
EOF
chmod +x "$tmp/stub/curl"
env -i PATH="$tmp/stub:/usr/bin:/bin" HOME="$tmp/stable-home" OFFSTAGE_RELEASE_BASE="file://$tmp/release" OFFSTAGE_BARE_RELEASE_BASE="file://$tmp/release" \
  bash "$tmp/plugin/bin/offstage-mcp" </dev/null >/dev/null 2>"$tmp/err" || { cat "$tmp/err"; exit 1; }
[ "$("$tmp/stable-home/.local/bin/offstage" version)" = "$stable" ] || { cat "$tmp/err"; exit 1; }
echo 'PASS a first stable plugin install uses the latest promoted release'
