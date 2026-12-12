#!/usr/bin/env bash
set -euo pipefail

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
old=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
new=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb

formula() {
    cat <<EOF
class Dragoon < Formula
  url "https://github.com/tombell/dragoon.git",
      tag:      "$1",
      revision: "$2"
  head "https://github.com/tombell/dragoon.git", branch: "main"
end
EOF
}

update() {
    ruby scripts/update-homebrew.rb "$1" "$2" "$tmp/dragoon.rb"
}

expect_failure() {
    if update "$@" 2>"$tmp/error"; then
        echo "Unexpectedly accepted $1 $2" >&2
        exit 1
    fi
    diff -u "$tmp/expected" "$tmp/dragoon.rb"
}

formula v0.9.0 "$old" > "$tmp/dragoon.rb"
formula v0.10.0 "$new" > "$tmp/expected"
update v0.10.0 "$new"
diff -u "$tmp/expected" "$tmp/dragoon.rb"
update v0.10.0 "$new"
update v0.9.1 "$old"
diff -u "$tmp/expected" "$tmp/dragoon.rb"
expect_failure v0.10.0 "$old"
expect_failure v0.11.0-rc.1 "$new"
expect_failure v0.11.0 abc123

echo 'class Dragoon < Formula; end' > "$tmp/expected"
cp "$tmp/expected" "$tmp/dragoon.rb"
expect_failure v0.11.0 "$new"
